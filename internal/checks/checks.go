// Package checks turns parsed servers into dependency, environment and network findings. Static checks
// only stat paths and read variables through Env: they never start a process, write or open a socket.
package checks

import (
	"fmt"
	"io/fs"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

// Env supplies the target OS, variables and filesystem observations used by static checks.
type Env struct {
	GOOS       string
	LookupEnv  func(string) (string, bool)
	Stat       func(string) (fs.FileInfo, error)
	Lstat      func(string) (fs.FileInfo, error)
	Executable func(string) bool
}

// Run performs static checks for every server the client would start.
func Run(env Env, servers []clients.Server) []diag.Finding {
	var findings []diag.Finding
	for _, server := range servers {
		if server.Disabled || server.Shadowed || server.Transport == "sdk" {
			continue
		}
		findings = append(findings, commandFindings(env, server)...)
		findings = append(findings, envFindings(env, server)...)
	}
	return findings
}

func checkFinding(code string, server clients.Server, message, resolution string) diag.Finding {
	info, ok := diag.Lookup(code)
	if !ok {
		panic(fmt.Sprintf("checkFinding: unregistered code %q", code))
	}
	if resolution == "" {
		resolution = checkResolutions[code]
	}
	return diag.Finding{
		Code: code, Category: info.Category, Severity: info.DefaultSeverity,
		Client: server.Source.Client, Server: server.Name, Source: server.Source.Position(),
		Message: message, Resolution: resolution,
	}
}

var checkResolutions = map[string]string{
	"MCP_DEP_001": "Install the program, check the name, or use an absolute path.",
	"MCP_DEP_002": "Make the file executable (chmod +x) or point command at the real program.",
	"MCP_DEP_003": "Use the absolute path shown, or set PATH in the server's env so the client finds it.",
	"MCP_DEP_004": "Install the runtime, or set PATH in the server's env to include the runtime's directory.",
	"MCP_DEP_005": "Use an absolute path, or set the server's cwd to an absolute directory.",
	"MCP_DEP_006": "Install Python from python.org, or turn off the python app execution aliases in Windows settings.",
	"MCP_DEP_007": "Create the directory or fix cwd.",
	"MCP_DEP_008": "Use an absolute command path or absolute PATH entries; relative entries depend on the client's working directory.",
	"MCP_ENV_001": "Set the variable where the client is started, or give the reference a default.",
	"MCP_ENV_002": "Set the variable if the server needs it, or remove it from env_vars.",
	"MCP_ENV_003": "Create the file or fix envFile; the client cannot load it.",
	"MCP_ENV_004": "Define the variable where the client is started (login shell profile or system environment), or in the server's env block.",
	"MCP_NET_001": "Check the host name in the URL and your DNS.",
	"MCP_NET_002": "Check that the server is running and the port is right.",
	"MCP_NET_003": "Check the network, firewall or proxy; the endpoint did not answer in time.",
	"MCP_NET_004": "Check the server's TLS certificate and the host name in the URL.",
	"MCP_NET_005": "Set the endpoint URL to a port between 1 and 65535.",
}

func hasRef(server clients.Server, field string) bool {
	for _, ref := range server.Refs {
		if ref.Field == field {
			return true
		}
	}
	return false
}

func clientName(id string) string {
	switch id {
	case "claude-code":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "claude-desktop":
		return "Claude Desktop"
	case "cursor":
		return "Cursor"
	case "vscode":
		return "VS Code"
	default:
		return id
	}
}
