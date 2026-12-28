### Fixed

- **A project nudge no longer dispatches before resumed jobs hold their leases
  (go-quicbaas#4205).** After a restart, an early webhook could start a task
  whose job was still being resumed, so the same task could run twice. The
  nudge now only polls the project's sources until the leases are settled.
