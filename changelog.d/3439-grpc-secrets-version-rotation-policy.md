### Fixed

- **The gRPC transport serves Secrets GetVersion, SetRotationPolicy and
  GetRotationPolicy** (#3439). The SDK secrets client sent all three, and the
  gRPC transport answered each with `UNIMPLEMENTED` even though the
  SecretsManagement proto and server already served them. Each now goes
  through the existing RPC, with the same request, response and typed errors
  as the other transports. GetVersion returns the version's payload. A version
  that is not positive is refused as invalid input before it is sent.
