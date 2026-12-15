# Security

To report a vulnerability, see [SECURITY.md](../SECURITY.md).

## What the tool touches

MCP Doctor reads the MCP configuration files of AI clients. Those files often contain
secrets such as tokens and API keys.

- Config files are read (at most 64 MiB each; larger files are skipped with a finding) and
  never written.
- Values that can hold credentials (arguments, environment values, header values, URLs) are
  kept as `diag.Secret` from the moment they are decoded and are never printed.
- URLs are shown as `scheme://host[:port]` only; any path, query, fragment or user info is
  replaced by `/…`.
- Parser error texts are never passed through, because they can quote file content: findings
  carry the position and a fixed message.
- Variable references such as `${API_KEY}` are recorded by name and never expanded.
- Static validation stats command paths and checks whether referenced environment variables
  are present. Environment values are never printed.
- `validate --endpoints` opens a TCP connection to each remote host and port. For `https`
  and `wss`, it also completes a verified TLS handshake. It sends no request or credentials.
  Without `--endpoints`, validation opens no remote connection.
- `clients`, `servers` and `validate` never start an MCP server. `test` may start or contact
  only an exact server selected on its command line, after the authority described below.

## Protocol-test authority boundary

`mcp-doctor test [--yes] [--timeout 30s] <client-id>:<server-name>...` rejects missing,
unknown, duplicate, ambiguous, disabled, shadowed and unsupported selectors before probing.
Without `--yes`, it prints a redacted target and asks immediately before each selected
server is started or contacted. EOF, non-terminal input and CI fail closed. `--yes` is
explicit authority only for the exact selectors named in that invocation; it is not
authority to test every configured server.

For stdio, the display includes the command but never arguments or environment values. For
HTTP, it uses the same origin-only URL redaction as `servers`; paths, queries, fragments and
user information remain hidden. Headers are also hidden. Results contain the negotiated
protocol version, advertised capability names and first-page counts, never item content.

After consent, configured arguments and environment are passed only to the selected stdio
command, without a shell. Configured HTTP headers are sent only to the selected exact
origin. Redirects are limited to three and must remain on that origin; normal TLS certificate
and hostname verification applies. No standalone GET request is made.

The probe negotiates modern `2026-07-28` `server/discover` or legacy
`initialize`/`notifications/initialized`, then may request only the first page of
`tools/list`, `resources/list` and `prompts/list` when the server advertises those
capabilities. It never follows cursors, invokes tools, reads resources, gets prompts,
subscribes, mutates server state or performs any other operation. The overall timeout is 30
seconds by default; handshake/discovery stages are bounded to 10 seconds and each list stage
to 5 seconds.

Stdio cleanup covers the started process and its descendants, with one limit on Unix. There
it starts a new process group, closes stdin, sends `TERM`, then sends `KILL` to the saved
group. A descendant that leaves that group, for example with `setsid()` or `setpgid()`,
does not receive those signals: it can keep running after the test, and `mcp-doctor` neither
detects nor reports it. Windows rejects `.cmd` and `.bat`, creates the
process suspended, assigns it to a kill-on-close Job Object, and only then resumes its initial
thread. Cleanup failures are reported rather than silently ignored.

## Controls in place

- `diag.Secret` redacts sensitive values in every output format; `Reveal()` is the only
  accessor.
- Logs go to stderr only.
- GitHub Actions are pinned by full commit SHA.
- govulncheck runs on every pull request.
- gitleaks scans the full git history on every pull request.
- Dependabot updates Go modules and GitHub Actions weekly.
- Workflows run with least-privilege permissions.
- The `main` branch is protected.

## Planned controls

Planned, not implemented yet:

- `scan` never starts MCP servers.
- Backups are written with `0600` permissions.

Legacy HTTP/SSE transport and static audit are outside the current protocol-test scope.
Machine-readable `scan` output belongs to M05; `test` currently produces human-readable
results and registered findings.
