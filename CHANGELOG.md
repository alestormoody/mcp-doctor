# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `mcp-doctor test [--yes] [--timeout 30s] <client-id>:<server-name>...`: a consent-gated protocol check for exact stdio and Streamable HTTP server selectors.
- Modern MCP `server/discover` and legacy `initialize`/`notifications/initialized` negotiation, followed by bounded first-page listing for advertised tools, resources and prompts capabilities.
- Protocol, authentication and process-cleanup finding codes (`MCP_PROT_001` through `MCP_PROT_006`, `MCP_AUTH_001` and `MCP_PROC_001`).
- Cross-platform process cleanup: Unix process groups, which do not cover descendants that leave the group, and Windows kill-on-close Job Objects assigned before the initial process thread resumes.
- Dependency and environment checks in `mcp-doctor validate` for commands, known runtimes, executable permissions, working directories, referenced variables and `envFile` paths.
- `mcp-doctor validate --endpoints`: opt-in TCP and verified TLS reachability checks that send no HTTP request or credentials.
- Dependency finding codes:
  - `MCP_DEP_001` (ERROR) command not found.
  - `MCP_DEP_002` (ERROR) command is not executable.
  - `MCP_DEP_003` (WARNING) command found in the shell but not on the client's PATH.
  - `MCP_DEP_004` (ERROR) runtime needed by the command is missing.
  - `MCP_DEP_005` (WARNING) command path is relative.
  - `MCP_DEP_006` (WARNING) command is a Windows Store app alias.
  - `MCP_DEP_007` (ERROR) working directory does not exist or is not a directory.
  - `MCP_DEP_008` (WARNING) command may be found only through a relative PATH entry.
- Environment finding codes:
  - `MCP_ENV_001` (ERROR) referenced environment variable is not set.
  - `MCP_ENV_002` (WARNING) variable listed for forwarding is not set.
  - `MCP_ENV_003` (WARNING) `envFile` does not exist.
  - `MCP_ENV_004` (WARNING, or INFO for VS Code and Cursor) variable is set in this shell but may not reach the client.
- Network finding codes, all WARNING:
  - `MCP_NET_001` endpoint host cannot be resolved.
  - `MCP_NET_002` endpoint refuses the connection.
  - `MCP_NET_003` endpoint did not answer in time.
  - `MCP_NET_004` TLS handshake with the endpoint failed.
  - `MCP_NET_005` endpoint port is invalid.

### Changed

- TOML syntax findings use clearer fixed messages, and all parse messages use sentence case.
- Unknown or unsupported fields are also reported for entries dropped by structure, missing-target or transport errors.

## [0.1.0] - 2026-12-04

### Added

- Go module and the `mcp-doctor version` command.
- Diagnostic core: `Secret` type, `Finding`, finding-code registry and exit codes 0/1/2.
- CI on Linux, macOS and Windows.
- GoReleaser snapshot build.
- Release workflow: on a `v*` tag on `main`, GitHub Release with archives for Linux, macOS and Windows, checksums, SPDX SBOMs and signed build provenance.
- Project documentation and GitHub templates.
- `mcp-doctor clients`: read-only discovery of MCP config files for Claude Code, Codex, Claude Desktop, Cursor and VS Code on macOS, Linux and Windows.
- Finding codes `MCP_DISC_001` (config file cannot be read) and `MCP_DISC_002` (config location cannot be resolved), both WARNING.
- `mcp-doctor servers`: lists every MCP server configured for the five clients, with client, scope, transport, target and file position. Values of arguments, environment variables and headers are never shown; URLs only as `scheme://host[:port]`.
- `mcp-doctor validate`: reports syntax and structure problems of every config file with file, line and column, and a summary line.
- JSON, JSONC and TOML parsing for Claude Code, Codex, Claude Desktop, Cursor and VS Code, with file, line and column for every server, variable references kept unexpanded and per-client scope precedence (Claude Code, Codex).
- Finding codes:
  - `MCP_PARSE_001` (ERROR) config file has a syntax error.
  - `MCP_PARSE_002` (ERROR) config file has an invalid structure.
  - `MCP_PARSE_003` (ERROR) server has neither a command nor a URL.
  - `MCP_PARSE_004` (WARNING) duplicate key.
  - `MCP_PARSE_005` (INFO) unknown or unsupported field in a server entry.
  - `MCP_PARSE_006` (WARNING) comments or trailing commas in a plain JSON file.
  - `MCP_PARSE_007` (WARNING) config file too large to parse.
  - `MCP_PARSE_008` (ERROR) transport type conflicts with the fields.
  - `MCP_PARSE_009` (WARNING) undefined input reference.
  - `MCP_PARSE_010` (INFO) file starts with a byte order mark.
- Decision record [0001](docs/decisions/0001-format-preserving-edits.md): how later releases will edit JSON, JSONC and TOML files without changing untouched bytes.

[Unreleased]: https://github.com/alestormoody/mcp-doctor/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/alestormoody/mcp-doctor/releases/tag/v0.1.0
