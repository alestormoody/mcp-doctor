# Dependency, environment and endpoint checks

`mcp-doctor validate` checks more than configuration syntax. For active servers it checks
commands, known runtimes, executable permissions, working directories, referenced environment
variables and `envFile` paths. Remote endpoints are checked only when `--endpoints` is given.

These checks install nothing, do not change `PATH`, start no process, run no remote code and
never print environment values. Static checks use file metadata and variable presence only.

## Findings

| Code | Severity | Title | When it appears | How to fix |
| ---- | -------- | ----- | --------------- | ---------- |
| `MCP_DEP_001` | ERROR | Command not found | A stdio command is absent from the client PATH, is a broken link or cannot be found at its explicit path. | Install the program, check the name, or use an absolute path. For Node.js use [nodejs.org](https://nodejs.org/); for Python use [python.org](https://www.python.org/downloads/); for `uv` or `uvx` use the [uv documentation](https://docs.astral.sh/uv/); for Docker use [Docker installation](https://docs.docker.com/get-docker/). If the value also contains arguments, move them into `args`. |
| `MCP_DEP_002` | ERROR | Command is not executable | The command resolves to a file the current user cannot execute, or to a directory. | Make the file executable (`chmod +x`) or point `command` at the real program. |
| `MCP_DEP_003` | WARNING | Command found in the shell but not on the client's PATH | On macOS, a Claude Desktop server command is available on the shell PATH but not on the modeled GUI PATH. | Use the absolute path shown, or set `PATH` in the server's `env` so the client finds it. For `npx` and `npm`, include the directory containing `node`. |
| `MCP_DEP_004` | ERROR | Runtime needed by the command is missing | On macOS or Linux, `npx` or `npm` is found but `node` is not on the same client PATH. | Install the runtime, or set `PATH` in the server's `env` to include the runtime's directory. Install Node.js from [nodejs.org](https://nodejs.org/). |
| `MCP_DEP_005` | WARNING | Command path is relative | A command contains a relative path and there is no usable absolute `cwd`. `~` is not expanded because no shell is started. | Use an absolute path, or set the server's `cwd` to an absolute directory. |
| `MCP_DEP_006` | WARNING | Command is a Windows Store app alias | A Python command resolves through `Microsoft\WindowsApps` instead of a Python installation. | Install Python from [python.org](https://www.python.org/downloads/), or turn off the Python app execution aliases in Windows settings. |
| `MCP_DEP_007` | ERROR | Working directory does not exist or is not a directory | An absolute, literal `cwd` is missing or points to something other than a directory. | Create the directory or fix `cwd`. |
| `MCP_DEP_008` | WARNING | Command may be found only through a relative PATH entry | A command is absent from every absolute PATH entry, while the PATH also contains a relative or empty entry. | Use an absolute command path or absolute PATH entries; relative entries depend on the client's working directory. |
| `MCP_ENV_001` | ERROR | Referenced environment variable is not set | A required environment reference has no default and the variable is absent from the environment where mcp-doctor runs. | Set the variable where the client is started, or give the reference a default. |
| `MCP_ENV_002` | WARNING | Variable listed for forwarding is not set | A variable named in Codex `env_vars` is absent, so Codex will not forward it. | Set the variable if the server needs it, or remove it from `env_vars`. |
| `MCP_ENV_003` | WARNING | envFile does not exist | An absolute, literal `envFile` path is missing or is not a regular file. | Create the file or fix `envFile`; the client cannot load it. |
| `MCP_ENV_004` | WARNING for Claude Desktop; INFO for VS Code and Cursor | Variable is set in this shell but may not reach the client | A referenced variable is present in this shell, but a GUI-launched client may receive a different environment. | Define the variable where the client is started (login shell profile or system environment), or in the server's `env` block. |
| `MCP_NET_001` | WARNING | Endpoint host cannot be resolved | The endpoint host fails DNS resolution during `validate --endpoints`. | Check the host name in the URL and your DNS. |
| `MCP_NET_002` | WARNING | Endpoint refuses the connection | A direct TCP connection is refused or the endpoint is otherwise unreachable. | Check that the server is running and the port is right. |
| `MCP_NET_003` | WARNING | Endpoint did not answer in time | DNS, TCP connection or TLS handshake does not complete within 5 seconds. | Check the network, firewall or proxy; the endpoint did not answer in time. |
| `MCP_NET_004` | WARNING | TLS handshake with the endpoint failed | Certificate verification or another TLS handshake step fails for an `https` or `wss` endpoint. | Check the server's TLS certificate and the host name in the URL. |
| `MCP_NET_005` | WARNING | Endpoint port is invalid | The endpoint URL has a port outside the valid range 1–65535. No connection is attempted. | Set the endpoint URL to a port between 1 and 65535. |

## Which PATH is used

Command lookup models the environment the client is expected to use:

| Client | PATH model | Confidence |
| ------ | ---------- | ---------- |
| Claude Code | The shell PATH visible to mcp-doctor. | High |
| Codex | The shell PATH visible to mcp-doctor. | High |
| VS Code | The login-shell PATH on macOS and Linux; otherwise the shell model. | Medium |
| Cursor | The login-shell PATH on macOS and Linux; otherwise the shell model. | Medium |
| Claude Desktop on macOS | `/usr/bin:/bin:/usr/sbin:/sbin`, the default PATH inherited by GUI applications. | Medium |
| Claude Desktop on Linux or Windows | The shell model. | Medium |

A literal `PATH` in the server's `env` replaces this model. Relative and empty PATH entries
are never searched because their meaning depends on the client's working directory; they can
produce `MCP_DEP_008`.

For example, suppose Claude Desktop on macOS configures `npx`, but Homebrew supplies it outside
the GUI PATH. Validation reports `MCP_DEP_003`. Set `command` to the absolute path of `npx` and
add a `PATH` entry in the server's `env` that contains the directory of `node`.

## Environment variables

Variables are judged against the environment where mcp-doctor runs. A reference with a default
is accepted, and a variable that is set to an empty value still counts as set. A GUI client can
receive a different environment from a terminal, so `MCP_ENV_004` records that uncertainty.
Only variable names and fields are reported; values are never printed.

## Endpoints (`--endpoints`)

For `http` and `ws`, validation opens a TCP connection and then closes it. For `https` and
`wss`, it also completes a TLS handshake with normal certificate and host-name verification,
then closes the connection. It sends no HTTP request, headers or credentials.

Each endpoint has a 5-second timeout. Endpoints are checked in parallel. Connections are direct:
proxy settings are not used, and a network finding notes this when a proxy variable is present.
Network findings are warnings because network state is transient.

## Not checked

- Fields containing variable references, because validation does not expand them.
- Docker daemon state or whether an image is present.
- Runtime versions.
- Windows `.cmd` shim behavior.

These checks are planned for later releases where they can be performed without weakening the
read-only, no-process guarantees of static validation.
