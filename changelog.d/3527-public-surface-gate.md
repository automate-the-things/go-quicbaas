### Added

- `make verify-public-surface` runs the guard of every public surface listed in `pkg/publicsurface` (the REST routes, the gRPC protos and the CLI's `init` flags), and `make lint` runs it. A guard that is skipped fails the build (#3527).

### Changed

- `make verify-api-shapes` compares the barrier, ceremony and bootstrap types of the TypeScript SDK with go-qrdb's field by field, and no longer by name only (#3527).
- `make verify-cli-flags` reads the help of each `quicbaas init` verb and fails when a verb loses a flag it shares with `xkmsctl init`, such as `--hostname` on `init initialize` (#3527).
- `make proto-breaking` compares `api/proto` with the merge base of main, or on main itself with the commit before, and no longer skips the check when buf is not on PATH: it installs the pinned buf into `.tmp/tools` and fails when it cannot (#3527).
