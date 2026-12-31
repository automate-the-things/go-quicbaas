### Fixed

- **`AppraiseQuote` carries the launch log on every transport.** `pcr_bank`
  and `launch_log` could be sent only over REST and QUIC, so a node that had
  launched more than one container could not be appraised over gRPC, Unix, MCP,
  the Go SDK or the CLI. All of them now carry both fields; the CLI flags are
  `--pcr-bank` and `--launch-log`. The Go SDK also gains the `image-signer`
  and `manifest-signer` endorsement-kind constants (#1663)
