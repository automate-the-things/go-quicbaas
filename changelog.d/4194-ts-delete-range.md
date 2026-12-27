### Fixed

- **"quicbaas ts delete" refuses a time range with only one end
  (go-quicbaas#4194).** With only `--start` or only `--end` the range was
  dropped, the delete was sent without one, and the command reported success.
  The command and the gRPC client now return an invalid-input error and send
  nothing.
