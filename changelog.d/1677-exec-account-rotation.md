### Fixed

- **A sandboxed codex session keeps working after an account rotation
  (go-quicbaas#1677).** The session moves to a new container that holds the
  new account's credential, and its conversation is replayed there.
