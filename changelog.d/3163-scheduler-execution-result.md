### Changed

- **Breaking:** scheduler job history splits a run's message from its output
  bytes (#3163). The CLI's `quicbaas scheduler job history --output json|yaml`
  key `output` is the handler's message; the new key `result` is the
  handler's output bytes, base64-encoded. REST and gRPC return the same
  `result` next to `output`.
- **Breaking:** the Go SDK's `scheduler.JobExecution.Result` now holds the
  run's output bytes only, and the new `JobExecution.Message` holds the
  message. `Result` is no longer filled from the message when a server sends
  no result. Migration: read `Message` where code read `Result` for the
  message text; base64-decode `.executions[].result` in scripts.
