# OS support

| OS | Architecture | CI-tested | Release binary | Status |
| -- | ------------ | --------- | -------------- | ------ |
| macOS | arm64 | yes | planned for v0.1 | pre-alpha |
| macOS | amd64 | build only | planned for v0.1 | pre-alpha |
| Linux | amd64 | yes | planned for v0.1 | pre-alpha |
| Linux | arm64 | build only | planned for v0.1 | pre-alpha |
| Windows | amd64 | yes | planned for v0.1 | pre-alpha |

"Build only" means the binary is cross-compiled by the GoReleaser snapshot build but tests
do not run on that platform.

Protocol process-tree tests execute natively on every CI matrix OS, including the real
Windows Job Object path on `windows-latest`. A Windows cross-compile can prove that code
builds, but it is not a substitute for that runtime cleanup gate.

On Unix (macOS and Linux) cleanup reaches only the server's process group. A descendant that
leaves the group is not stopped; see [Security](security.md).

Windows on arm64 is not planned for v0.1.

The minimum Go version to build from source is 1.26.

Config file locations per OS: [Supported clients and config paths](clients.md).
