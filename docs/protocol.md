# Consent-gated protocol testing

`mcp-doctor test` checks protocol compatibility for explicitly selected MCP servers. Unlike
the static commands, it starts a stdio server or contacts a remote endpoint, so authority is
part of its command contract.

```text
mcp-doctor test [--yes] [--timeout 30s] <client-id>:<server-name>...
```

Each selector is an exact client ID and configured server name. All selectors are resolved
before probing; missing, unknown, duplicate, ambiguous, disabled, shadowed or unsupported
targets fail without starting or contacting a server. There is no implicit bulk mode.

## Consent and redaction

In interactive use, the command displays and asks about each target immediately before that
server is started or contacted. Declining stops the command. EOF, a non-terminal input or a
CI environment fails closed instead of assuming consent.

`--yes` supplies non-interactive authority only for every exact selector written in that
invocation. It does not broaden discovery, authorize other configured servers or persist
authority for a later command.

The consent display and results are deliberately bounded:

- stdio shows the configured command, but hides arguments and environment values;
- HTTP shows only the redacted origin (`scheme://host[:port]/…`) and hides headers;
- paths, queries, fragments, URL user information and configured secrets are not printed;
- results show the negotiated version, advertised capability names and first-page counts,
  never list item content.

## Protocol sequence and bounds

The probe first attempts the modern `2026-07-28` `server/discover` exchange and requires
that version in the returned `supportedVersions`. When the protocol permits fallback, it
uses legacy `initialize` followed by `notifications/initialized`. It reports which era and
protocol version succeeded.

A JSON-RPC error that only modern servers return (`-32020`, `-32021` or `-32022`) never
causes a fallback. Otherwise the probe falls back when:

- discovery returns any other JSON-RPC error;
- an HTTP server answers 400, 404 or 405 without a JSON-RPC error;
- a stdio server exits, or stays silent for the whole discovery stage. An overall
  `--timeout` that is not longer than that stage leaves no time for this fallback.

A legacy stdio server may send `ping` while a request is pending; the probe answers it.

For advertised capabilities, it may make one request each for `tools/list`,
`resources/list` and `prompts/list`. It counts only the first returned page and reports when
the server advertises another cursor. It does not follow that cursor.

The default overall timeout is 30 seconds per selected server. The handshake or discovery
stage has a 10-second bound, and each list stage has a 5-second bound. `--timeout` changes
the overall bound, not the per-stage bounds. Responses are size-bounded as well.

Failures distinguish process start, transport, timeout, malformed response, incompatible
handshake, JSON-RPC, authentication and cleanup errors through registered diagnostic codes.

## Transport authority and cleanup

Stdio execution uses the configured executable directly, never through a shell. Arguments,
environment and working directory are applied only after consent. On Unix the child starts
in a new process group; cleanup closes stdin, sends `TERM`, then sends `KILL` to the saved
group so descendants still in that group are covered. A descendant that moved to another
session or process group is not stopped or reported. On Windows, `.cmd` and `.bat` targets are
rejected. A native process is created with `CREATE_SUSPENDED`, assigned to a kill-on-close
Job Object, and resumed only after assignment; closing the Job owns descendant cleanup.

Streamable HTTP uses configured headers only after consent and only for the selected exact
origin. Redirects must remain on that origin and are limited to three. Standard TLS
certificate and hostname verification remains enabled. The transport makes MCP POST
requests; it does not issue a standalone GET.

## Non-goals

The command never invokes a tool, reads a resource, retrieves a prompt, subscribes to
updates, performs mutation, follows list pagination or prints returned item content. Legacy
HTTP/SSE transport is not implemented. Static audit and machine-readable `scan` output are
separate work; M05 owns diagnostic aggregation and JSON output.
