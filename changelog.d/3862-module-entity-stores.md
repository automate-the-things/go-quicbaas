### Changed

- A fleet node keeps its enrollment credentials, and the CLI its session, as a record of the DAO-backed store (#3862). A node that has the `credentials.json` of an earlier release enrolls again at its first start, so the enrollment endpoint must be reachable then. `quicbaas fleet undeploy` removes the old file, or delete it by hand. The CLI does not read the token file of an earlier release: sign in again to replace it.

### Fixed

- `quicbaas fleet undeploy` without `--purge-workspaces` removes only the credentials the daemon wrote, and refuses a `projects_root` that shares a directory with them before it stops or removes anything (#3862).
- Signing in or out leaves a file at the token path that is not a QuicBaaS token unchanged and reports it, and a failed sign-in keeps the old token (#3862).
- A listing of stored records by name ends when the store limits the page size (#3862).
