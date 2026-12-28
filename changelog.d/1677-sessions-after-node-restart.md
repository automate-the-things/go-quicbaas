### Added

- A persistent session survives a restart of the fleet node it runs on. At its start the node reports the sessions whose process is gone, and the next prompt resumes each on the same node with its configuration and transcript. The node service has a new call for it, `FleetRuntime.ResumeSession`, with the permission and the checks of `Spawn` (#1677).
- A resume applies the sandbox mode the server and the tenant require now, and carries the project's workspace storage and the named workspace of the session. A prompt that names another backend than the one a persistent session was spawned with is refused (#1677).

### Fixed

- The events of a session on a fleet node reach its log after the node restarts. The node numbered them from 1 again, and the control plane took them for events it already held (#1677).
- An event of a fleet node is no longer lost when the control plane writes to the session's log at the same time, or when the event stream breaks. The control plane numbers the event when it stores it, and the node sends each event that is not acknowledged again, in order. An event that arrives twice is stored once (#1677).
- The answer of a turn on a fleet node is in the session's log once. It was there twice when the node had sent the text as events and returned it too (#1677).
- The control plane no longer stops with `send on closed channel` when a client detaches from a session while an event is stored (#1677).
- A session that is not persistent is closed with the reason `node_restart` when its fleet node restarts. It stayed `active`, and a prompt answered "session not found" (#1677).
- A fleet node resumes a session once. A second request waits for the first, and one that is sent again after a lost answer gets the first answer, so the session keeps the container and the credential grant it was given (#1677).
- Closing a session on a fleet node ends its process and withdraws its credential grants on every cluster member, also when another member resumed it. A node's report never reopens a closed session, and a failed resume is tried again on every member (#1677).
- A fleet node that reports a session before its registration is back sends the report again; it was refused for good. A session the restarted node still runs keeps its tenant, so the events of its next turns reach its log (#1677).
- A session whose fleet node cannot resume it answers with an error that names the node's restart, and keeps its record. REST answers 409 and gRPC `FAILED_PRECONDITION` (#1677).
- A prompt to a fleet node that does not run the session's backend says so. It read as a restart of the node (#1677).
- A prompt to a session whose process a node restart took, or that is closed, answers 409 on REST and `FAILED_PRECONDITION` on gRPC. It was accepted, and its turn failed later; for a closed session the answer was an internal error (#1677).
- A prompt that reaches a cluster member which never held the session asks the session's node before it is accepted. A close whose node cannot be looked up fails and leaves the session open for a retry; it closed the session over a running process (#1677).
- A session whose workspace has a forge credential no longer runs without it after its fleet node restarted. A resume delivers the current credential before the first turn, and is refused while the daemon has no source for it (#1677).
- A node's report about a session that is not bound to it ends with `PERMISSION_DENIED`, and the node's other reports are sent at once (#1677).
