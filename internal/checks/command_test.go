package checks

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

func TestCmdFindings(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		client   string
		command  string
		vars     map[string]string
		files    map[string]string
		mutate   func(*clients.Server)
		want     []string
		contains []string
	}{
		{name: "found", goos: "linux", client: "claude-code", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "exe"}},
		{name: "missing", goos: "linux", client: "claude-code", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, want: []string{"MCP_DEP_001"}, contains: []string{"Configured command", "Claude Code"}},
		{name: "file not executable", goos: "linux", client: "claude-code", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "file"}, want: []string{"MCP_DEP_002"}},
		{name: "directory not executable", goos: "linux", client: "claude-code", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "dir"}, want: []string{"MCP_DEP_002"}, contains: []string{"directory"}},
		{name: "relative PATH uncertain", goos: "linux", client: "claude-code", command: "mcpd-x", vars: map[string]string{"PATH": "rel:/b"}, want: []string{"MCP_DEP_008"}},
		{name: "relative PATH beats non executable", goos: "linux", client: "claude-code", command: "mcpd-x", vars: map[string]string{"PATH": "/a:rel"}, files: map[string]string{"/a/mcpd-x": "file"}, want: []string{"MCP_DEP_008"}},
		{name: "absolute broken", goos: "linux", client: "codex", command: "/opt/x", files: map[string]string{"/opt/x": "broken"}, want: []string{"MCP_DEP_001"}, contains: []string{"broken link"}},
		{name: "absolute not executable", goos: "linux", client: "codex", command: "/opt/x", files: map[string]string{"/opt/x": "file"}, want: []string{"MCP_DEP_002"}},
		{name: "desktop shell only", goos: "darwin", client: "claude-desktop", command: "npx", vars: map[string]string{"PATH": "/opt/homebrew/bin"}, files: map[string]string{"/opt/homebrew/bin/npx": "exe"}, want: []string{"MCP_DEP_003"}, contains: []string{"available on your shell PATH", "/usr/bin:/bin:/usr/sbin:/sbin"}},
		{name: "desktop absent", goos: "darwin", client: "claude-desktop", command: "mcpd-x", vars: map[string]string{"PATH": "/opt/homebrew/bin"}, want: []string{"MCP_DEP_001"}},
		{name: "desktop gui found", goos: "darwin", client: "claude-desktop", command: "npx", vars: map[string]string{"PATH": "/opt/homebrew/bin"}, files: map[string]string{"/usr/bin/npx": "exe", "/usr/bin/node": "exe"}},
		{name: "literal env PATH wins", goos: "darwin", client: "claude-desktop", command: "mcpd-x", vars: map[string]string{"PATH": "/shell"}, files: map[string]string{"/opt/homebrew/bin/mcpd-x": "exe"}, mutate: func(s *clients.Server) { s.Env = map[string]diag.Secret{"PATH": diag.NewSecret("/opt/homebrew/bin")} }},
		{name: "referenced env PATH ignored", goos: "darwin", client: "claude-desktop", command: "mcpd-x", vars: map[string]string{"PATH": "/shell"}, files: map[string]string{"/shell/mcpd-x": "exe"}, mutate: func(s *clients.Server) {
			s.Env = map[string]diag.Secret{"PATH": diag.NewSecret("${PATH}")}
			s.Refs = []clients.VarRef{{Field: "env.PATH"}}
		}, want: []string{"MCP_DEP_003"}},
		{name: "desktop linux shell", goos: "linux", client: "claude-desktop", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "exe"}},
		{name: "claude code darwin shell", goos: "darwin", client: "claude-code", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "exe"}},
		{name: "cursor darwin shell", goos: "darwin", client: "cursor", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "exe"}},
		{name: "vscode darwin shell", goos: "darwin", client: "vscode", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "exe"}},
		{name: "codex darwin shell", goos: "darwin", client: "codex", command: "mcpd-x", vars: map[string]string{"PATH": "/b"}, files: map[string]string{"/b/mcpd-x": "exe"}},
		{name: "windows path", goos: "windows", client: "vscode", command: "npx", vars: map[string]string{"PATH": `C:\n`}, files: map[string]string{`C:\n\npx.cmd`: "file"}},
		{name: "windows env Path", goos: "windows", client: "vscode", command: "mcpd-x", vars: map[string]string{"PATH": `C:\shell`}, files: map[string]string{`C:\n\mcpd-x.exe`: "file"}, mutate: func(s *clients.Server) { s.Env = map[string]diag.Secret{"Path": diag.NewSecret(`C:\n`)} }},
		{name: "windows exact PATH wins duplicate casing", goos: "windows", client: "vscode", command: "mcpd-x", files: map[string]string{`C:\good\mcpd-x.exe`: "file"}, mutate: func(s *clients.Server) {
			s.Env = map[string]diag.Secret{"Path": diag.NewSecret(`C:\bad`), "PATH": diag.NewSecret(`C:\good`)}
		}},
		{name: "windows partial referenced PATH uses literal entry", goos: "windows", client: "vscode", command: "tool", files: map[string]string{`C:\Tools\tool.exe`: "file"}, mutate: func(s *clients.Server) {
			s.Env = map[string]diag.Secret{"Path": diag.NewSecret(`C:\Tools;${env:Path}`)}
			s.Refs = []clients.VarRef{{Field: "env.Path"}}
		}},
		{name: "windows store alias wins before real python", goos: "windows", client: "vscode", command: "python", vars: map[string]string{"PATH": `C:\Users\u\Microsoft\WindowsApps;C:\Python`}, files: map[string]string{`C:\Users\u\Microsoft\WindowsApps\python.exe`: "alias", `C:\Python\python.exe`: "file"}, want: []string{"MCP_DEP_006"}},
		{name: "windows UNC command skipped", goos: "windows", client: "vscode", command: `\\server\share\tool.exe`},
		{name: "windows UNC PATH skipped", goos: "windows", client: "vscode", command: "tool", vars: map[string]string{"PATH": `\\server\share`}},
		{name: "relative no cwd", goos: "linux", client: "codex", command: "./bin/x", want: []string{"MCP_DEP_005"}},
		{name: "tilde relative", goos: "linux", client: "codex", command: "~/x", want: []string{"MCP_DEP_005"}, contains: []string{`"~"`}},
		{name: "relative usable cwd", goos: "linux", client: "codex", command: "./bin/x", files: map[string]string{"/w": "dir", "/w/./bin/x": "exe"}, mutate: func(s *clients.Server) { s.Cwd = "/w" }},
		{name: "relative absent from cwd", goos: "linux", client: "codex", command: "./bin/x", files: map[string]string{"/w": "dir"}, mutate: func(s *clients.Server) { s.Cwd = "/w" }, want: []string{"MCP_DEP_001"}},
		{name: "windows rooted relative not joined to cwd", goos: "windows", client: "codex", command: `\tools\x.exe`, files: map[string]string{`C:\w`: "dir"}, mutate: func(s *clients.Server) { s.Cwd = `C:\w` }, want: []string{"MCP_DEP_005"}},
		{name: "windows drive relative not joined to cwd", goos: "windows", client: "codex", command: `D:x.exe`, files: map[string]string{`C:\w`: "dir"}, mutate: func(s *clients.Server) { s.Cwd = `C:\w` }, want: []string{"MCP_DEP_005"}},
		{name: "cwd missing", goos: "linux", client: "codex", mutate: func(s *clients.Server) { s.Cwd = "/missing" }, want: []string{"MCP_DEP_007"}, contains: []string{"does not exist"}},
		{name: "cwd is file", goos: "linux", client: "codex", files: map[string]string{"/f": "file"}, mutate: func(s *clients.Server) { s.Cwd = "/f" }, want: []string{"MCP_DEP_007"}, contains: []string{"not a directory"}},
		{name: "windows UNC cwd skipped", goos: "windows", client: "codex", mutate: func(s *clients.Server) { s.Cwd = `\\server\share` }},
		{name: "relative cwd ignored", goos: "linux", client: "codex", mutate: func(s *clients.Server) { s.Cwd = "w" }},
		{name: "referenced cwd ignored", goos: "linux", client: "codex", mutate: func(s *clients.Server) { s.Cwd = "/missing"; s.Refs = []clients.VarRef{{Field: "cwd"}} }},
		{name: "referenced command ignored", goos: "linux", client: "codex", command: "mcpd-x", mutate: func(s *clients.Server) { s.Refs = []clients.VarRef{{Field: "command"}} }},
		{name: "http ignored", goos: "linux", client: "codex", command: "mcpd-x", mutate: func(s *clients.Server) { s.Transport = "http" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := srv(tc.client, "docs", "stdio", tc.command)
			if tc.mutate != nil {
				tc.mutate(&s)
			}
			got := commandFindings(fakeEnv(tc.goos, tc.vars, tc.files), s)
			if codes := codesOf(got); !slices.Equal(codes, tc.want) {
				t.Fatalf("codes = %v, want %v; findings: %+v", codes, tc.want, got)
			}
			for _, part := range tc.contains {
				if len(got) == 0 || !strings.Contains(got[0].Message, part) {
					t.Errorf("message %q does not contain %q", firstCmdMessage(got), part)
				}
			}
			validateCmdFindings(t, got)
		})
	}
}

func TestCmdRunSkips(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*clients.Server)
	}{
		{"disabled", func(s *clients.Server) { s.Disabled = true }},
		{"shadowed", func(s *clients.Server) { s.Shadowed = true }},
		{"sdk", func(s *clients.Server) { s.Transport = "sdk" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := srv("codex", "docs", "stdio", "missing")
			tc.mutate(&s)
			if got := Run(fakeEnv("linux", map[string]string{"PATH": "/b"}, nil), []clients.Server{s}); len(got) != 0 {
				t.Fatalf("Run() = %+v, want no findings", got)
			}
		})
	}
}

func TestCmdCanariesAreNotReported(t *testing.T) {
	s := srv("codex", "docs", "stdio", "missing")
	s.Args = []diag.Secret{diag.NewSecret("CANARY-CMD-ARG")}
	s.Env = map[string]diag.Secret{"PATH": diag.NewSecret("/CANARY-PATH"), "TOKEN": diag.NewSecret("CANARY-CMD-ENV")}
	got := commandFindings(fakeEnv("linux", nil, nil), s)
	validateCmdFindings(t, got)
	for _, finding := range got {
		text := finding.Message + " " + finding.Resolution
		for _, canary := range []string{"CANARY-CMD-ARG", "CANARY-CMD-ENV", "/CANARY-PATH"} {
			if strings.Contains(text, canary) {
				t.Errorf("finding leaks %q: %+v", canary, finding)
			}
		}
	}
}

func TestCmdCommandArgumentsAreRedacted(t *testing.T) {
	for _, command := range []string{"mcp-server --token CANARY-COMMAND-SECRET", "https://user:CANARY-COMMAND-SECRET@example.test/tool"} {
		s := srv("codex", "docs", "stdio", command)
		got := commandFindings(fakeEnv("linux", map[string]string{"PATH": "/bin"}, nil), s)
		if len(got) != 1 || strings.Contains(got[0].Message, "CANARY-COMMAND-SECRET") {
			t.Fatalf("command finding leaked configured value: %+v", got)
		}
	}
}

func TestCmdRuntimes(t *testing.T) {
	tests := []struct {
		goos, command, want string
	}{
		{"linux", "npx", "Node.js"}, {"linux", "npm", "Node.js"}, {"linux", "node", "Node.js"},
		{"linux", "python", "Python"}, {"linux", "python3", "Python"}, {"linux", "py", "Python"},
		{"linux", "pip", "Python"}, {"linux", "pip3", "Python"}, {"linux", "uv", "uv"},
		{"linux", "uvx", "uv"}, {"linux", "docker", "Docker"}, {"linux", "mcpd-other", "Install the program"},
		{"windows", `C:\n\NPX.CMD`, "Node.js"},
	}
	for _, tc := range tests {
		t.Run(tc.goos+"/"+tc.command, func(t *testing.T) {
			got := commandFindings(fakeEnv(tc.goos, map[string]string{"PATH": "/nowhere"}, nil), srv("codex", "docs", "stdio", tc.command))
			if !slices.Equal(codesOf(got), []string{"MCP_DEP_001"}) || !strings.Contains(got[0].Resolution, tc.want) {
				t.Fatalf("findings = %+v, want DEP_001 resolution containing %q", got, tc.want)
			}
		})
	}
	got := commandFindings(fakeEnv("linux", map[string]string{"PATH": "/b"}, nil), srv("codex", "docs", "stdio", "npx -y pkg"))
	if len(got) != 1 || !strings.Contains(got[0].Resolution, "move them into args") {
		t.Fatalf("whitespace command findings = %+v", got)
	}
}

func TestCmdCompanion(t *testing.T) {
	tests := []struct {
		name    string
		goos    string
		client  string
		command string
		vars    map[string]string
		files   map[string]string
		mutate  func(*clients.Server)
		want    []string
	}{
		{name: "absolute npx missing node", goos: "linux", client: "codex", command: "/home/u/.nvm/bin/npx", vars: map[string]string{"PATH": "/usr/bin"}, files: map[string]string{"/home/u/.nvm/bin/npx": "exe"}, want: []string{"MCP_DEP_004"}},
		{name: "absolute npx node present", goos: "linux", client: "codex", command: "/home/u/.nvm/bin/npx", vars: map[string]string{"PATH": "/usr/bin"}, files: map[string]string{"/home/u/.nvm/bin/npx": "exe", "/usr/bin/node": "exe"}},
		{name: "desktop absolute npx gui path", goos: "darwin", client: "claude-desktop", command: "/opt/npx", vars: map[string]string{"PATH": "/shell"}, files: map[string]string{"/opt/npx": "exe"}, want: []string{"MCP_DEP_004"}},
		{name: "desktop absolute npx env node", goos: "darwin", client: "claude-desktop", command: "/opt/npx", files: map[string]string{"/opt/npx": "exe", "/node/bin/node": "exe"}, mutate: func(s *clients.Server) { s.Env = map[string]diag.Secret{"PATH": diag.NewSecret("/node/bin")} }},
		{name: "windows npx no companion", goos: "windows", client: "vscode", command: "npx", vars: map[string]string{"PATH": `C:\n`}, files: map[string]string{`C:\n\npx.cmd`: "file"}},
		{name: "relative node uncertain", goos: "linux", client: "codex", command: "/opt/npx", vars: map[string]string{"PATH": "/a:rel"}, files: map[string]string{"/opt/npx": "exe", "/a/node": "file"}, want: []string{"MCP_DEP_008"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := srv(tc.client, "docs", "stdio", tc.command)
			if tc.mutate != nil {
				tc.mutate(&s)
			}
			got := commandFindings(fakeEnv(tc.goos, tc.vars, tc.files), s)
			if !slices.Equal(codesOf(got), tc.want) {
				t.Fatalf("findings = %+v, want codes %v", got, tc.want)
			}
		})
	}
}

func TestCmdStoreAlias(t *testing.T) {
	tests := []struct {
		name string
		path string
		kind string
		want []string
	}{
		{"store alias", `C:\Users\u\AppData\Local\Microsoft\WindowsApps\python.exe`, "alias", []string{"MCP_DEP_006"}},
		{"regular python", `C:\Python312\python.exe`, "file", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := commandFindings(fakeEnv("windows", map[string]string{"PATH": `C:\bin`}, map[string]string{tc.path: tc.kind}), srv("vscode", "docs", "stdio", tc.path))
			if !slices.Equal(codesOf(got), tc.want) {
				t.Fatalf("findings = %+v, want %v", got, tc.want)
			}
			if len(got) > 0 && strings.Contains(got[0].Message, tc.path) {
				t.Fatalf("finding exposes configured path: %q", got[0].Message)
			}
		})
	}
}

func TestCmdRealFS(t *testing.T) {
	dir := tempTree(t)
	tool := mkTool(t, dir, "mcpd-fake-tool", true)
	env := realEnv(t, map[string]string{"PATH": dir})
	for _, command := range []string{"mcpd-fake-tool", tool} {
		if got := commandFindings(env, srv("codex", "docs", "stdio", command)); len(got) != 0 {
			t.Errorf("command %q findings = %+v", command, got)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	nonExec := mkTool(t, dir, "mcpd-noexec", false)
	if got := codesOf(commandFindings(env, srv("codex", "docs", "stdio", nonExec))); !slices.Equal(got, []string{"MCP_DEP_002"}) {
		t.Errorf("non-executable codes = %v", got)
	}
	target := filepath.Join(dir, "removed")
	link := filepath.Join(dir, "broken-link")
	if err := os.Symlink(target, link); err != nil {
		t.Logf("symlink unavailable: %v", err)
	} else if got := codesOf(commandFindings(env, srv("codex", "docs", "stdio", link))); !slices.Equal(got, []string{"MCP_DEP_001"}) {
		t.Errorf("broken-link codes = %v", got)
	}
	s := srv("codex", "docs", "stdio", "./mcpd-fake-tool")
	s.Cwd = dir
	if got := commandFindings(env, s); len(got) != 0 {
		t.Errorf("cwd-relative findings = %+v", got)
	}
}

func validateCmdFindings(t *testing.T, findings []diag.Finding) {
	t.Helper()
	for _, finding := range findings {
		if err := finding.Validate(); err != nil {
			t.Errorf("invalid finding %+v: %v", finding, err)
		}
		if finding.Resolution == "" {
			t.Errorf("finding has empty resolution: %+v", finding)
		}
	}
}

func firstCmdMessage(findings []diag.Finding) string {
	if len(findings) == 0 {
		return ""
	}
	return findings[0].Message
}
