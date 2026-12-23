### Fixed

- The MCP server serves the `xkms_ca_tcg_enroll` tool, for the system tenant only, and the Go SDK's TCG device enrollment call works over MCP (#1661).
- Generating a CRL for a named tenant other than the caller's is refused before the CA is called, as on the other certificate authority calls (#1661).
- A certificate requested over the `KeystoreService` gets a key of the requested algorithm, and an unknown algorithm is refused. A bare IP address in the SAN list stays an IP SAN when the certificate also carries a tenant SPIFFE SAN (#1661).

### Changed

- REST `GET /api/v1/trust/cross-signed-roots` requires `certs:read` instead of `trust:read`, as on gRPC and MCP (#1661).
