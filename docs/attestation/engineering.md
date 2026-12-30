# Attestation — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Build, test and operate. Feature folder: `docs/attestation/`.

## Tests

Every Verifier layer is tested with **real evidence** built by
`pkg/service/attestationtest`: an AK CA and an AK certificate carrying
tcg-cap-verifiedTPMRestricted, a COSE_Sign1 signed CoRIM, and a TPMS_ATTEST
quote signed by the AK — the go-xkms primitives run for real, never through a
double. `attestationtest.MemoryStore` is the in-memory `AttestationStore`.

| Scope | Where |
|---|---|
| Service (appraisal, refusal of unsigned baselines, divergence, revoked signer, tenancy, store failures) | `pkg/service/attestation_verifier_test.go` |
| Replaced Verifier, stored results | `pkg/service/attestation_verifier_seam_test.go`, `attestation_results_test.go` |
| gRPC server | `pkg/api/grpc/server_attestation_verifier_test.go` |
| REST server | `pkg/api/rest/handlers_attestation_verifier_test.go` |
| MCP server | `pkg/api/mcp/attestation_verifier_mcp_test.go` |
| SDK end to end over the embedded transport | `sdk/go/services_attestation_verifier_test.go` |
| SDK transports (what the server received) | `sdk/go/transport/{grpc,rest,mcp,unix}/…verifier…_test.go` |
| CLI (real SDK client, embedded transport, real Verifier) | `cmd/quicbaas/attestation_test.go` |
| Integration, every transport, live server | `test/integration/cli/attestation_verifier_test.go` |
| Integration, launch-signer endorsements and golden-values import | `test/integration/cli/attestation_measured_launch_test.go` |
| Attested-peer aliases | `sdk/go/xkms/peer_reexport_test.go`, `peer_devid_reexport_test.go` |

```bash
make test-attestation
make coverage-attestation
make bench-attestation
make integration-test-attestation   # devcontainer
```

## Operating notes

- Store a `reference-signer` endorsement for each reference-value provider before
  publishing its reference values; until then `PutReferenceValues` refuses. Store the
  `ak-root` endorsement for the CA that issues attestation-key certificates before
  appraising; until then the `ak-certificate` check reports `absent`.
- Reference values are checked against the current endorsements at every
  appraisal: rotating a provider's CA means storing the new endorsement before
  deleting the old one.
- A CoRIM's validity window is enforced at both storage and appraisal time; an
  expired CoRIM stops verifying and the baseline check reports `absent`.
