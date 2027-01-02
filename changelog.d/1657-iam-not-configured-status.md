### Fixed

- **The REST policy and audit endpoints answer 503, not 500, on a server
  without IAM (go-quicbaas#1657).** The message and error code are unchanged,
  so a client can tell a component that is not configured from a server fault.
