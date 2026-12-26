### Added

- **A server can be composed with engine profiles (go-quicbaas#2694).**
  `WithProfile` adds a `Profile`: the task sources, validators, job runners,
  hooks, prompts, workflow definitions and account providers of one kind of
  work, with its start and stop. The server records each profile it starts. A
  server that finds a recorded profile it was not composed with refuses to
  start with a `ProfileNotComposedError`. The SDLC module still runs as
  before.
