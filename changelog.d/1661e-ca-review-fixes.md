### Fixed

- The MCP server serves the `xkms_ca_tcg_enroll` tool, for the system tenant only, and the Go SDK's TCG device enrollment call works over MCP (#1661).
- Generating a CRL for a named tenant other than the caller's is refused before the CA is called, as on the other certificate authority calls (#1661).
- Every refused EK or AK certificate request writes one audit event naming the principal and the requested type, on REST, QUIC, gRPC (`TCGCAService` and `TrustedCAService`), MCP and the certificate service, including a request refused because the caller is not in the system tenant (#1661).
- The Go SDK sends an IDevID request over a Unix socket to the certificate service, which every node serves, and over gRPC on TCP to `TrustedCAService` (#1661).
- A certificate requested over the `KeystoreService` gets a key of the requested algorithm, and an unknown algorithm is refused. A bare IP address in the SAN list stays an IP SAN when the certificate also carries a tenant SPIFFE SAN (#1661).

### Changed

- REST `GET /api/v1/trust/cross-signed-roots` requires `certs:read` instead of `trust:read`, as on gRPC and MCP (#1661).
