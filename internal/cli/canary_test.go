package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alestormoody/mcp-doctor/internal/checks"
	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/probe"
)

// TestCanary puts a unique marker in every value position and in syntax-error tokens of all five clients'
// files, then proves no marker reaches stdout or stderr of servers and validate.
func TestCanary(t *testing.T) {
	home, cwd := withEnv(t)
	write(t, filepath.Join(home, ".claude.json"), `{"mcpServers": {
	  "cc1": {"command": "run", "args": ["--token", "CANARYARG3"], "env": {"K": "CANARYENV1", "D": "${X:-CANARYDEF8}", "PATH": "/CANARYPTH10"}},
  "cc2": {"type": "http", "url": "https://u:CANARYUSR4@h.example/CANARYPATH5?q=CANARYQRY6", "headers": {"Authorization": "CANARYHDR2"}}
}}`)
	write(t, filepath.Join(home, ".codex", "config.toml"), `[mcp_servers.cx1]
url = "https://h.example/CANARYPATH5?k=CANARYQRY6"
http_headers = { "X-Key" = "CANARYHDR2" }
[mcp_servers.cx1.oauth]
client_secret = "CANARYSEC7"
[mcp_servers.cx2]
command = "run"
args = ["CANARYARG3"]
env = { K = "CANARYENV1" }
`)
	write(t, filepath.Join(cwd, ".codex", "config.toml"), "[mcp_servers.bad]\ncommand = CANARYSYN9\n")
	write(t, filepath.Join(userConfig(home), "Claude", "claude_desktop_config.json"),
		`{"mcpServers": {"cd1": {"command": "run", "args": ["CANARYARG3"], "env": {"K": "CANARYENV1"}}}}`)
	write(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers": {
  "cu1": {"url": "https://CANARYUSR4@h.example/CANARYPATH5", "headers": {"A": "CANARYHDR2"},
          "auth": {"CLIENT_ID": "id", "CLIENT_SECRET": "CANARYSEC7"}}
}}`)
	write(t, filepath.Join(cwd, ".cursor", "mcp.json"), `{"mcpServers": CANARYSYN9}`)
	write(t, filepath.Join(userConfig(home), "Code", "User", "mcp.json"), `{"servers": {
  "vs1": {"type": "http", "url": "https://h.example?t=CANARYQRY6", "headers": {"A": "CANARYHDR2"}},
  "vs2": {"command": "run", "args": ["CANARYARG3"], "env": {"K": "CANARYENV1"}}
}}`)

	endpointNet = func() checks.Net {
		return checks.Net{Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Err: errors.New("connection refused")}
		}}
	}
	for _, args := range [][]string{{"servers"}, {"validate"}, {"validate", "--endpoints"}} {
		code, out, errw := run(args...)
		cmd := strings.Join(args, " ")
		if code != 1 {
			t.Errorf("%s: code=%d, want 1 (two syntax errors)", cmd, code)
		}
		if strings.Contains(out, "CANARY") || strings.Contains(errw, "CANARY") {
			t.Errorf("%s leaked a value:\nstdout:\n%s\nstderr:\n%s", cmd, out, errw)
		}
		if strings.Count(out, "MCP_PARSE_001") != 2 {
			t.Errorf("%s: want two syntax findings:\n%s", cmd, out)
		}
		if cmd == "validate" && !strings.Contains(out, " 8 servers, ") {
			t.Errorf("validate did not count the servers:\n%s", out)
		}
	}
	_, out, _ := run("servers")
	for _, name := range []string{"cc1", "cc2", "cx1", "cx2", "cd1", "cu1", "vs1", "vs2"} {
		if !strings.Contains(out, " "+name+" ") {
			t.Errorf("server %s not listed, the check would be vacuous:\n%s", name, out)
		}
	}
}

func TestCanaryTestCommandDoesNotLeakConfiguredValues(t *testing.T) {
	server := testServer("cursor", "remote", "http")
	deps := testDeps([]clients.Server{server}, strings.NewReader(""), false, new(int))
	deps.probe = func(context.Context, clients.Server, probe.Options) probe.Result {
		return probe.Result{Era: probe.EraModern, ProtocolVersion: probe.ModernVersion, Capabilities: probe.Capabilities{Tools: true}, Lists: []probe.ListOutcome{{Method: probe.MethodToolsList, Count: 1}}}
	}
	var out, errOut bytes.Buffer
	code := execute([]string{"test", "--yes", "cursor:remote"}, &out, &errOut, deps)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	for _, marker := range []string{"CANARYARG", "CANARYENV", "CANARYHEADER", "CANARYUSER", "CANARYPATH", "CANARYQUERY"} {
		if strings.Contains(out.String()+errOut.String(), marker) {
			t.Errorf("test leaked %q: out=%q err=%q", marker, out.String(), errOut.String())
		}
	}
}
