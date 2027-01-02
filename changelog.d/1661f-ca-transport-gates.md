### Security

- The gRPC, Unix and embedded CA service and the gRPC `KeystoreService` refuse a tenant's request for a service-kind SPIFFE identity, as REST and MCP already did (#1661).
- An EK or AK certificate request that carries only a public key is refused on every CA service transport, because it is no evidence that a TPM holds the key; REST and QUIC answer it with 501 and the refusal of a tenant other than the system tenant on the TCG routes with 403, both with their text, instead of an internal error (#1661).
- The certificate service's `IssueDeviceIdentity` refuses EK and AK issuance on REST, MCP, Unix, QUIC and embedded, the system tenant included, and audits each refusal: EK and AK issuance is unavailable until the evidence flow exists. IDevID issuance is unchanged (#1661).
- Revoking a certificate while naming another tenant is refused (#1661).
- An IDevID request that carries `qualifying_data` is refused with an invalid-argument error naming the field, on every transport, instead of being issued with the value dropped (#1661).
- The MCP `xkms.ca.signCSR` tool refuses an `attestation_*` argument of the wrong JSON type with an error naming it, instead of reading it as absent (#1661).
- The Go SDK reports an error when an `IsRevoked` reply has no `revoked` field, instead of "not revoked" (#1661).

### Added

- `TrustedCAService/IssueDeviceIdentity` on gRPC issues an IDevID certificate and returns the IAK certificate with it (#1661).

### Fixed

- `ca.tcg.trust_anchor_paths` reaches the CA a node builds, standalone and in a cluster (#1661).
- After a node adopts another CA, every transport serves the adopted CA, also when two adoptions run at the same time (#1661).
- A node that adopts a CA the gRPC `KeystoreService` cannot use no longer keeps signing with the replaced CA there (#1661).
- The Go SDK no longer retries a certificate-minting call over gRPC or MCP, which could issue a second certificate (#1661).
- The MCP `xkms.ca.issueCert` tool accepts a request with no `profile` (#1661).
- A tenant that lists scheduler jobs with no owner type also sees the system-owned jobs that target it (#1661).
