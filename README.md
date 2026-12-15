# MCP Doctor

MCP Doctor is a local, read-only-by-default command-line tool that diagnoses Model Context Protocol (MCP) server configurations across AI clients.

**Status:** Pre-alpha. `mcp-doctor clients` lists where five AI clients keep their MCP config files, `mcp-doctor servers` lists the MCP servers configured in them with file and position, and `mcp-doctor validate` reports syntax, structure, dependency, environment and opt-in endpoint problems. These commands are read-only and never start a server. `mcp-doctor test` performs a bounded, consent-gated protocol check of only the exact servers named on its command line. `mcp-doctor version` prints the version.

Planned milestones: see [docs/roadmap.md](docs/roadmap.md).

## Install

Download the archive for your system from [Releases](https://github.com/alestormoody/mcp-doctor/releases), extract it and put `mcp-doctor` (`mcp-doctor.exe` on Windows) on your `PATH`. No runtime is needed. To check the download, see [Verifying a download](docs/releasing.md#verifying-a-download).

With Go installed you can also build it: `go install github.com/alestormoody/mcp-doctor/cmd/mcp-doctor@latest`.

## Same name, different tools

MCP Doctor (https://github.com/alestormoody/mcp-doctor) is a separate project. Not affiliated with other projects that use a similar name, including the npm packages `mcp-doctor` (Crooj026) and `@wigu/mcp-doctor` (realwigu), the PyPI packages `mcp-doctor` (Jiansen) and `mcp-config-doctor`, and the GitHub repositories `destilabs/mcp-doctor` and `vishalhabib99/mcp-doctor`. Several of them install a command called `mcp-doctor` too. To see which one runs on your machine, use `which -a mcp-doctor` (Windows: `where mcp-doctor`); `mcp-doctor version` prints the full name, version and project URL.

## Documentation

- [Supported clients and config paths](docs/clients.md)
- [Servers and validate](docs/servers.md)
- [Dependency, environment and endpoint checks](docs/dependencies.md)
- [Consent-gated protocol testing](docs/protocol.md)
- [OS support](docs/os-support.md)
- [Exit codes](docs/exit-codes.md)
- [Roadmap](docs/roadmap.md)
- [Releasing](docs/releasing.md)
- [Contributing](CONTRIBUTING.md)
- [Security policy](SECURITY.md)

## License

Apache License 2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE).

Not affiliated with Anthropic, OpenAI, Cursor or Microsoft; MCP is the Model Context Protocol.
