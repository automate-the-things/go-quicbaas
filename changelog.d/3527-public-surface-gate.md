### Added

- `make verify-public-surface` runs the guard of every public surface listed in `pkg/publicsurface` (the REST routes, the gRPC protos and the CLI's `init` flags), and `make lint` runs it. A guard that is skipped fails the build (#3527).

### Changed

- `make proto-breaking` compares `api/proto` with the merge base of main, or on main itself with the commit before, and no longer skips the check when buf is not on PATH: it installs the pinned buf into `.tmp/tools` and fails when it cannot (#3527).
