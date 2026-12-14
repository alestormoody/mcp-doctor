package checks

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

func envFindings(env Env, server clients.Server) []diag.Finding {
	var findings []diag.Finding
	if server.EnvFile != "" && !hasRef(server, "envFile") && isAbs(env.GOOS, server.EnvFile) &&
		(env.GOOS != "windows" || !isNetworkPath(server.EnvFile)) {
		info, err := env.Stat(server.EnvFile)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			findings = append(findings, checkFinding("MCP_ENV_003", server,
				fmt.Sprintf("envFile %s does not exist", server.EnvFile), ""))
		case err == nil && !info.Mode().IsRegular():
			findings = append(findings, checkFinding("MCP_ENV_003", server,
				fmt.Sprintf("envFile %s is not a file", server.EnvFile), ""))
		}
	}

	var refs []clients.VarRef
	seen := make(map[string]int)
	for _, ref := range server.Refs {
		if ref.Kind != "env" || ref.HasDefault {
			continue
		}
		if i, ok := seen[ref.Name]; ok {
			if strings.HasPrefix(refs[i].Field, "env_vars[") && !strings.HasPrefix(ref.Field, "env_vars[") {
				refs[i] = ref
			}
			continue
		}
		seen[ref.Name] = len(refs)
		refs = append(refs, ref)
	}

	for _, ref := range refs {
		_, set := env.LookupEnv(ref.Name)
		if !set {
			code := "MCP_ENV_001"
			message := fmt.Sprintf("Environment variable %q referenced in %s is not set in this environment", ref.Name, ref.Field)
			if strings.HasPrefix(ref.Field, "env_vars[") {
				code = "MCP_ENV_002"
				message = fmt.Sprintf("Variable %q listed in %s is not set in this environment; Codex will not forward it", ref.Name, ref.Field)
			}
			findings = append(findings, checkFinding(code, server, message, ""))
			continue
		}

		switch server.Source.Client {
		case "claude-desktop", "vscode", "cursor":
			fd := checkFinding("MCP_ENV_004", server,
				fmt.Sprintf("Variable %q is set in this shell but may not reach %s when it is started from the Dock, Start menu or desktop", ref.Name, clientName(server.Source.Client)), "")
			if server.Source.Client == "vscode" || server.Source.Client == "cursor" {
				fd.Severity = diag.SeverityInfo
			}
			findings = append(findings, fd)
		}
	}
	return findings
}
