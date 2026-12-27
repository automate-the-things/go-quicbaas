### Fixed

- **A cluster test no longer passes when no node answers (go-quicbaas#1697).**
  The integration helper that detects a standalone node took silence, or a
  cluster without a leader, for standalone, and the test returned early. It
  now fails and names the nodes.
