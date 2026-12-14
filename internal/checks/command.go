package checks

import (
	"fmt"
	"strings"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

// guiPATH is the launchd default inherited by macOS GUI applications.
const guiPATH = "/usr/bin:/bin:/usr/sbin:/sbin"

type runtimeHint struct {
	resolution string
	needsNode  bool
	storeAlias bool
}

var runtimeHints = map[string]runtimeHint{
	"npx":     {resolution: "Install Node.js from https://nodejs.org, or use an absolute path and set PATH in the server's env to include node's directory.", needsNode: true},
	"npm":     {resolution: "Install Node.js from https://nodejs.org, or use an absolute path and set PATH in the server's env to include node's directory.", needsNode: true},
	"node":    {resolution: "Install Node.js from https://nodejs.org, or point command at the Node.js executable."},
	"python":  {resolution: "Install Python from https://www.python.org/downloads/, or point command at the Python executable.", storeAlias: true},
	"python3": {resolution: "Install Python from https://www.python.org/downloads/, or point command at the Python executable.", storeAlias: true},
	"py":      {resolution: "Install Python from https://www.python.org/downloads/, or point command at the Python executable.", storeAlias: true},
	"pip":     {resolution: "Install Python from https://www.python.org/downloads/, or point command at the Python executable.", storeAlias: true},
	"pip3":    {resolution: "Install Python from https://www.python.org/downloads/, or point command at the Python executable.", storeAlias: true},
	"uv":      {resolution: "Install uv from https://docs.astral.sh/uv/, or point command at the uv executable."},
	"uvx":     {resolution: "Install uv from https://docs.astral.sh/uv/, or point command at the uvx executable."},
	"docker":  {resolution: "Install Docker from https://docs.docker.com/get-docker/, or point command at the Docker executable."},
}

func commandFindings(env Env, server clients.Server) []diag.Finding {
	if server.Transport != "stdio" {
		return nil
	}

	findings, usableCwd := cwdFindings(env, server)
	if server.Command == "" || hasRef(server, "command") {
		return findings
	}

	pathList, fromEnv, gui := clientPATH(env, server)
	pathext, _ := env.LookupEnv("PATHEXT")
	command := server.Command
	if hasSep(env.GOOS, command) && !isAbs(env.GOOS, command) {
		if !usableCwd || env.GOOS == "windows" && !cwdRelativeWindows(command) {
			message := commandLabel(command) + " is a relative path; it depends on the client's working directory"
			if strings.HasPrefix(command, "~") {
				message += ` and "~" is not expanded without a shell`
			}
			return append(findings, checkFinding("MCP_DEP_005", server, message, ""))
		}
		command = joinPath(env.GOOS, server.Cwd, command)
	}

	resolved, result := lookPath(env, command, pathList, pathext)
	hint := runtimeHintFor(env.GOOS, server.Command)
	if gui && (result == lookNotFound || result == lookRelativeOnly) {
		shellPATH, _ := env.LookupEnv("PATH")
		if shellResolved, shellResult := lookPath(env, command, shellPATH, pathext); shellResult == lookFound {
			message := fmt.Sprintf("%s is found at %s in your shell, but %s starts servers with PATH %s",
				commandLabel(server.Command), shellResolved, clientName(server.Source.Client), guiPATH)
			resolution := checkResolutions["MCP_DEP_003"]
			if hint.needsNode {
				resolution += " Or set PATH in the server's env to include node's directory."
			}
			return append(findings, checkFinding("MCP_DEP_003", server, message, resolution))
		}
	}
	if result == lookFound {
		return append(findings, companionFindings(env, server, resolved, pathList, hint)...)
	}

	return append(findings, commandResultFinding(env, server, resolved, result, fromEnv, hint)...)
}

func cwdFindings(env Env, server clients.Server) ([]diag.Finding, bool) {
	if server.Cwd == "" || hasRef(server, "cwd") || !isAbs(env.GOOS, server.Cwd) ||
		env.GOOS == "windows" && isNetworkPath(server.Cwd) {
		return nil, false
	}
	info, err := env.Stat(server.Cwd)
	if err != nil {
		message := fmt.Sprintf("Working directory %s does not exist", server.Cwd)
		return []diag.Finding{checkFinding("MCP_DEP_007", server, message, "")}, false
	}
	if !info.IsDir() {
		message := fmt.Sprintf("Working directory %s is not a directory", server.Cwd)
		return []diag.Finding{checkFinding("MCP_DEP_007", server, message, "")}, false
	}
	return nil, true
}

func cwdRelativeWindows(command string) bool {
	if strings.HasPrefix(command, `\`) || strings.HasPrefix(command, "/") {
		return false
	}
	return len(command) < 2 || command[1] != ':'
}

func clientPATH(env Env, server clients.Server) (path string, fromEnv, gui bool) {
	pathKey := ""
	if _, ok := server.Env["PATH"]; ok {
		pathKey = "PATH"
	} else if env.GOOS == "windows" {
		for key := range server.Env {
			if strings.EqualFold(key, "PATH") && (pathKey == "" || key < pathKey) {
				pathKey = key
			}
		}
	}
	if pathKey != "" {
		configured := server.Env[pathKey].Reveal()
		if !hasRef(server, "env."+pathKey) || hasAbsolutePATHEntry(env.GOOS, configured) {
			return configured, true, false
		}
	}
	if env.GOOS == "darwin" && server.Source.Client == "claude-desktop" {
		return guiPATH, false, true
	}
	path, _ = env.LookupEnv("PATH")
	return path, false, false
}

func hasAbsolutePATHEntry(goos, pathList string) bool {
	for _, entry := range splitPathList(goos, pathList) {
		if isAbs(goos, entry) {
			return true
		}
	}
	return false
}

func commandResultFinding(env Env, server clients.Server, resolved string, result lookResult, fromEnv bool, hint runtimeHint) []diag.Finding {
	client := clientName(server.Source.Client)
	resolution := hint.resolution
	if resolution == "" {
		resolution = checkResolutions["MCP_DEP_001"]
	}
	if strings.ContainsAny(server.Command, " \t\r\n") {
		resolution += " If the value holds arguments, move them into args."
	}
	switch result {
	case lookFound:
		return nil
	case lookSkipped:
		return nil
	case lookStoreAlias:
		if hint.storeAlias {
			message := commandLabel(server.Command) + " resolves to a Windows Store app execution alias"
			return []diag.Finding{checkFinding("MCP_DEP_006", server, message, "")}
		}
		message := commandLabel(server.Command) + " is not executable"
		return []diag.Finding{checkFinding("MCP_DEP_002", server, message, "")}
	case lookNotFound:
		message := fmt.Sprintf("%s not found on %s's PATH", commandLabel(server.Command), client)
		if fromEnv {
			message = commandLabel(server.Command) + " not found on the PATH set in the server's env"
		}
		return []diag.Finding{checkFinding("MCP_DEP_001", server, message, resolution)}
	case lookBrokenLink:
		message := commandLabel(server.Command) + " is a broken link"
		return []diag.Finding{checkFinding("MCP_DEP_001", server, message, resolution)}
	case lookNotExecutable:
		if env.GOOS == "windows" && hint.storeAlias && isWindowsStoreAlias(resolved) {
			message := commandLabel(server.Command) + " resolves to a Windows Store app execution alias"
			return []diag.Finding{checkFinding("MCP_DEP_006", server, message, "")}
		}
		message := commandLabel(server.Command) + " is not executable"
		if info, err := env.Stat(resolved); err == nil && info.IsDir() {
			message += " (it is a directory)"
		}
		return []diag.Finding{checkFinding("MCP_DEP_002", server, message, "")}
	case lookRelativeOnly:
		message := commandLabel(server.Command) + " may be found only through a relative PATH entry"
		return []diag.Finding{checkFinding("MCP_DEP_008", server, message, "")}
	default:
		return nil
	}
}

func commandLabel(command string) string {
	if strings.ContainsAny(command, " \t\r\n") {
		return "Configured command"
	}
	return fmt.Sprintf("Command %q", command)
}

func runtimeHintFor(goos, command string) runtimeHint {
	return runtimeHints[baseName(goos, command)]
}

func companionFindings(env Env, server clients.Server, resolved, pathList string, hint runtimeHint) []diag.Finding {
	if env.GOOS != "windows" && hint.needsNode {
		if _, result := lookPath(env, "node", pathList, ""); result == lookRelativeOnly {
			message := commandLabel(server.Command) + " needs node, which may be found only through a relative PATH entry"
			return []diag.Finding{checkFinding("MCP_DEP_008", server, message, "")}
		} else if result != lookFound && result != lookSkipped {
			message := commandLabel(server.Command) + " needs node on the PATH, and node is not found there"
			return []diag.Finding{checkFinding("MCP_DEP_004", server, message, "")}
		}
	}
	if env.GOOS == "windows" && hint.storeAlias {
		if isWindowsStoreAlias(resolved) {
			message := commandLabel(server.Command) + " resolves to a Windows Store app execution alias"
			return []diag.Finding{checkFinding("MCP_DEP_006", server, message, "")}
		}
	}
	return nil
}
