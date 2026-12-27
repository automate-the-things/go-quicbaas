### Added

- A persistent session survives a restart of the fleet node it runs on. At its start the node reports the sessions whose process is gone, and the next prompt resumes each on the same node with its configuration and transcript. The node service has a new call for it, `FleetRuntime.ResumeSession`, with the permission and the checks of `Spawn` (#1677).
- A resume applies the sandbox mode the server and the tenant require now, and carries the project's workspace storage and the named workspace of the session. A prompt that names another backend than the one a persistent session was spawned with is refused (#1677).

### Fixed

- The events of a session on a fleet node reach its log after the node restarts. The node numbered them from 1 again, and the control plane took them for events it already held (#1677).
- A session that is not persistent is closed with the reason `node_restart` when its fleet node restarts. It stayed `active`, and a prompt answered "session not found" (#1677).
- A session whose fleet node cannot resume it answers with an error that names the node's restart, and keeps its record. REST answers 409 and gRPC `FAILED_PRECONDITION` (#1677).
