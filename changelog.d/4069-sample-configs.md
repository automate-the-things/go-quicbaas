### Fixed

- **The sample configurations load and validate (go-quicbaas#4069).**
  The sample configurations under `configs/` load and validate, and their
  usage lines name commands that start the server. The cluster samples use
  `server.mode: cluster` and list their members in `raft.join_addresses`.
