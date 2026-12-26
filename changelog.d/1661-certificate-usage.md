### Fixed

- A certificate request with the usage `both` or an unknown usage is refused
  as invalid input instead of being issued as a server certificate, on issue
  and on CSR signing. `both` is refused until the go-xkms release in use
  carries the `tls-peer` profile. An unknown usage number over gRPC is
  refused too, and the Go SDK's gRPC transport no longer sends an unknown
  usage as "unspecified" (#1661).
