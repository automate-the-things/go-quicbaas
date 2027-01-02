### Fixed

- **An empty launch log is the same as none when a quote is appraised
  (go-quicbaas#1663).** `POST /api/v1/attestation/appraise-quote` with
  `"launch_log": []` used to add a `launch-log` check that the same request
  over gRPC and MCP did not get. The service now reads an empty list as no
  list, so all transports answer alike.
