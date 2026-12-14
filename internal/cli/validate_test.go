package cli

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alestormoody/mcp-doctor/internal/checks"
)

func TestValidateClean(t *testing.T) {
	home, _ := withEnv(t)
	tool(t, "mcpd-fake-x")
	tool(t, "mcpd-fake-y")
	write(t, filepath.Join(home, ".cursor", "mcp.json"), "{\"mcpServers\": {\"a\": {\"command\": \"mcpd-fake-x\"}}}\n")
	write(t, filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.b]\ncommand = \"mcpd-fake-y\"\n")
	code, out, errw := run("validate")
	if code != 0 || errw != "" || out != "2 files checked, 2 servers, 0 errors, 0 warnings\n" {
		t.Errorf("code=%d out=%q err=%q", code, out, errw)
	}
}

func TestValidateNone(t *testing.T) {
	withEnv(t)
	code, out, _ := run("validate")
	if code != 0 || out != "0 files checked, 0 servers, 0 errors, 0 warnings\n" {
		t.Errorf("code=%d out=%q", code, out)
	}
}

func TestValidateErrors(t *testing.T) {
	home, _ := withEnv(t)
	cursor := filepath.Join(home, ".cursor", "mcp.json")
	write(t, cursor, "{\"mcpServers\": {\n")
	cc := filepath.Join(home, ".claude.json")
	write(t, cc, "{\"mcpServers\": {\"r\": {\"url\": \"https://h.example\"}}}\n")
	desktop := filepath.Join(userConfig(home), "Claude", "claude_desktop_config.json")
	absTool := filepath.ToSlash(tool(t, "mcpd-fake-desktop"))
	write(t, desktop, "{\n  // note\n  \"mcpServers\": {\"f\": {\"command\": \""+absTool+"\"}}\n}\n")
	code, out, _ := run("validate")
	if code != 1 {
		t.Errorf("code=%d", code)
	}
	for _, prefix := range []string{
		"ERROR MCP_PARSE_001 " + cursor + ":",
		"ERROR MCP_PARSE_008 " + cc + ":1:",
		"WARNING MCP_PARSE_006 " + desktop + ":2:",
	} {
		if !strings.Contains(out, "\n"+prefix) && !strings.HasPrefix(out, prefix) {
			t.Errorf("no line starting %q:\n%s", prefix, out)
		}
	}
	if strings.HasPrefix(out, "\n") {
		t.Errorf("validate output starts with a blank line:\n%s", out)
	}
	if !strings.HasSuffix(out, "\n3 files checked, 1 server, 2 errors, 1 warning\n") {
		t.Errorf("summary wrong:\n%s", out)
	}
}

func TestValidateWarningsOnly(t *testing.T) {
	home, _ := withEnv(t)
	tool(t, "mcpd-fake-warning")
	write(t, filepath.Join(home, ".cursor", "mcp.json"), "{\"mcpServers\": {\"a\": {\"command\": \"mcpd-fake-warning\",},},}\n")
	code, out, _ := run("validate")
	if code != 0 || !strings.Contains(out, "WARNING MCP_PARSE_006 ") ||
		!strings.HasSuffix(out, "\n1 file checked, 1 server, 0 errors, 1 warning\n") {
		t.Errorf("code=%d out:\n%s", code, out)
	}
}

func TestValidateDeps(t *testing.T) {
	t.Run("missing command", func(t *testing.T) {
		home, _ := withEnv(t)
		path := filepath.Join(home, ".cursor", "mcp.json")
		write(t, path, `{"mcpServers":{"missing":{"command":"mcpd-fake-missing"}}}`)
		code, out, _ := run("validate")
		if code != 1 || !strings.Contains(out, "ERROR MCP_DEP_001 "+path+":") {
			t.Errorf("code=%d out:\n%s", code, out)
		}
	})

	t.Run("environment reference", func(t *testing.T) {
		home, _ := withEnv(t)
		tool(t, "mcpd-fake-env")
		path := filepath.Join(home, ".claude.json")
		write(t, path, `{"mcpServers":{"env":{"command":"mcpd-fake-env","env":{"TOKEN":"${MCPD_FAKE_UNSET}"}}}}`)
		code, out, _ := run("validate")
		if code != 1 || !strings.Contains(out, "MCP_ENV_001") || !strings.Contains(out, "MCPD_FAKE_UNSET") {
			t.Errorf("code=%d out:\n%s", code, out)
		}
		setVar(t, "MCPD_FAKE_UNSET", "present")
		code, out, _ = run("validate")
		if code != 0 || strings.Contains(out, "MCP_ENV_001") {
			t.Errorf("after set: code=%d out:\n%s", code, out)
		}
	})

	t.Run("missing cwd", func(t *testing.T) {
		home, _ := withEnv(t)
		tool(t, "mcpd-fake-cwd")
		missing := filepath.ToSlash(filepath.Join(home, "missing-dir"))
		write(t, filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.cwd]\ncommand = \"mcpd-fake-cwd\"\ncwd = \""+missing+"\"\n")
		code, out, _ := run("validate")
		if code != 1 || !strings.Contains(out, "MCP_DEP_007") {
			t.Errorf("code=%d out:\n%s", code, out)
		}
	})
}

func TestValidateNoSocket(t *testing.T) {
	home, _ := withEnv(t)
	write(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers":{"remote":{"url":"https://h.example/private?q=secret"}}}`)
	code, _, _ := run("validate")
	if code != 0 {
		t.Errorf("code=%d", code)
	}
}

func TestValidateEndpoints(t *testing.T) {
	home, _ := withEnv(t)
	write(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers":{"remote":{"url":"https://user:secret@h.example/private?q=secret"}}}`)
	dials := 0
	endpointNet = func() checks.Net {
		return checks.Net{Dial: func(context.Context, string, string) (net.Conn, error) {
			dials++
			return nil, &net.OpError{Op: "dial", Err: errors.New("connection refused")}
		}}
	}
	code, out, _ := run("validate", "--endpoints")
	if code != 0 || dials != 1 || !strings.Contains(out, "WARNING MCP_NET_002") ||
		!strings.Contains(out, "https://h.example/…") || strings.Contains(out, "secret") || strings.Contains(out, "private") {
		t.Errorf("code=%d dials=%d out:\n%s", code, dials, out)
	}
}

func TestValidateExtraArgs(t *testing.T) {
	if code, out, _ := run("validate", "x"); code != 2 || out != "" {
		t.Errorf("code=%d out=%q", code, out)
	}
}
