package checks

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

type fakeInfo struct {
	name string
	dir  bool
	mode fs.FileMode
}

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.dir }
func (f fakeInfo) Sys() any           { return nil }

// fakeEnv returns an environment backed by maps, with target-OS path matching.
func fakeEnv(goos string, vars map[string]string, files map[string]string) Env {
	find := func(values map[string]string, key string) (string, bool) {
		for k, v := range values {
			if k == key || goos == "windows" && strings.EqualFold(k, key) {
				return v, true
			}
		}
		return "", false
	}
	info := func(path string, lstat bool) (fs.FileInfo, error) {
		kind, ok := find(files, path)
		if !ok || kind == "broken" && !lstat {
			return nil, fs.ErrNotExist
		}
		return fakeInfo{name: filepath.Base(path), dir: kind == "dir", mode: map[string]fs.FileMode{
			"file": 0o644, "exe": 0o755, "dir": fs.ModeDir | 0o755, "broken": fs.ModeSymlink, "alias": fs.ModeIrregular,
		}[kind]}, nil
	}
	return Env{
		GOOS:      goos,
		LookupEnv: func(key string) (string, bool) { return find(vars, key) },
		Stat:      func(path string) (fs.FileInfo, error) { return info(path, false) },
		Lstat:     func(path string) (fs.FileInfo, error) { return info(path, true) },
		Executable: func(path string) bool {
			kind, _ := find(files, path)
			return kind == "exe" || goos == "windows" && kind == "file"
		},
	}
}

// srv builds the smallest normalized server useful to checks tests.
func srv(client, name, transport, command string) clients.Server {
	return clients.Server{Name: name, Transport: transport, Command: command,
		Source: clients.Source{Client: client, Path: "/cfg.json", Line: 1, Col: 1}}
}

// codesOf projects findings onto their stable codes.
func codesOf(fds []diag.Finding) []string {
	return slices.Collect(func(yield func(string) bool) {
		for _, fd := range fds {
			if !yield(fd.Code) {
				return
			}
		}
	})
}

// realEnv returns an Env that uses the real filesystem but only caller-provided variables.
func realEnv(t testing.TB, vars map[string]string) Env {
	t.Helper()
	return Env{GOOS: runtime.GOOS, LookupEnv: func(key string) (string, bool) { v, ok := vars[key]; return v, ok },
		Stat: os.Stat, Lstat: os.Lstat, Executable: func(path string) bool {
			if runtime.GOOS == "windows" {
				return true
			}
			info, err := os.Stat(path)
			return err == nil && info.Mode()&0o111 != 0
		}}
}

// mkTool creates a harmless file that tests may resolve but never run.
func mkTool(t testing.TB, dir, name string, executable bool) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		name += ".exe"
	}
	mode := fs.FileMode(0o644)
	if executable {
		mode = 0o755
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("not a program\n"), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// tempTree creates a path containing both a space and a non-ASCII rune.
func tempTree(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "dir ü")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCheckResolutions(t *testing.T) {
	want := []string{
		"MCP_DEP_001", "MCP_DEP_002", "MCP_DEP_003", "MCP_DEP_004", "MCP_DEP_005", "MCP_DEP_006", "MCP_DEP_007", "MCP_DEP_008",
		"MCP_ENV_001", "MCP_ENV_002", "MCP_ENV_003", "MCP_ENV_004",
		"MCP_NET_001", "MCP_NET_002", "MCP_NET_003", "MCP_NET_004", "MCP_NET_005",
	}
	if len(checkResolutions) != len(want) {
		t.Errorf("checkResolutions has %d entries, want %d", len(checkResolutions), len(want))
	}
	for _, code := range want {
		if _, ok := diag.Lookup(code); !ok {
			t.Errorf("%s is not registered", code)
		}
		if checkResolutions[code] == "" {
			t.Errorf("%s has no resolution", code)
		}
	}
	for code := range checkResolutions {
		if _, ok := diag.Lookup(code); !ok {
			t.Errorf("resolution exists for unregistered code %s", code)
		}
	}
}

func TestCheckFinding(t *testing.T) {
	s := srv("codex", "docs", "stdio", "tool")
	got := checkFinding("MCP_DEP_001", s, "missing tool", "custom fix")
	if got.Category != "dependency" || got.Severity != diag.SeverityError || got.Client != "codex" ||
		got.Server != "docs" || got.Source != "/cfg.json:1:1" || got.Message != "missing tool" || got.Resolution != "custom fix" {
		t.Errorf("checkFinding explicit resolution = %+v", got)
	}
	got = checkFinding("MCP_DEP_001", s, "missing tool", "")
	if got.Resolution != checkResolutions["MCP_DEP_001"] {
		t.Errorf("default resolution = %q", got.Resolution)
	}
	defer func() {
		if recover() == nil {
			t.Error("unregistered code did not panic")
		}
	}()
	_ = checkFinding("MCP_DEP_999", s, "", "")
}

func TestRunSkips(t *testing.T) {
	servers := []clients.Server{
		srv("codex", "active", "stdio", "tool"),
		srv("codex", "sdk", "sdk", "tool"),
		srv("codex", "disabled", "stdio", "tool"),
		srv("codex", "shadowed", "stdio", "tool"),
	}
	servers[2].Disabled = true
	servers[3].Shadowed = true
	if got := Run(fakeEnv("linux", map[string]string{"PATH": "/bin"}, map[string]string{"/bin/tool": "exe"}), servers); len(got) != 0 {
		t.Errorf("Run() = %+v, want no findings", got)
	}
}

func TestHasRef(t *testing.T) {
	s := srv("codex", "x", "stdio", "tool")
	s.Refs = []clients.VarRef{{Field: "command", Kind: "env", Name: "TOOL"}, {Field: "args[0]", Kind: "input", Name: "arg"}}
	for _, tc := range []struct {
		field string
		want  bool
	}{{"command", true}, {"args[0]", true}, {"cwd", false}} {
		if got := hasRef(s, tc.field); got != tc.want {
			t.Errorf("hasRef(%q) = %v, want %v", tc.field, got, tc.want)
		}
	}
}

func TestClientName(t *testing.T) {
	for id, want := range map[string]string{"claude-code": "Claude Code", "codex": "Codex", "claude-desktop": "Claude Desktop", "cursor": "Cursor", "vscode": "VS Code", "other": "other"} {
		if got := clientName(id); got != want {
			t.Errorf("clientName(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestSharedHelpers(t *testing.T) {
	dir := tempTree(t)
	tool := mkTool(t, dir, "helper-tool", true)
	env := realEnv(t, map[string]string{"PATH": dir})
	if _, err := env.Stat(tool); err != nil || !env.Executable(tool) {
		t.Errorf("created tool is not executable: %v", err)
	}
	if got := codesOf([]diag.Finding{{Code: "MCP_DEP_001"}}); !slices.Equal(got, []string{"MCP_DEP_001"}) {
		t.Errorf("codesOf() = %v", got)
	}
}
