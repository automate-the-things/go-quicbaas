# Attestation — API

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The capability on every transport, with permissions. Feature folder: `docs/attestation/`.

The SDK entry point is `client.Security().Attestation()`. Every verb below is on
every transport:

- REST: the route in the table. QUIC serves the same routes over HTTP/3.
- gRPC: `quicbaas.attestation.v1.AttestationService/<Verb>`. The Unix socket
  serves the same methods.
- MCP: the tool in the table.
- Embedded: the SDK method with the verb's name, in process.

| Verb | REST and QUIC | MCP tool | Permission |
|---|---|---|---|
| Verify | `POST /api/v1/attestation/verify` | `quicbaas_attestation_verify` | `attestation:verify` |
| VerifyChain | `POST /api/v1/attestation/verify-chain` | `quicbaas_attestation_verify_chain` | `attestation:verify` |
| AttestContainer | `POST /api/v1/attestation/attest-container` | `quicbaas_attestation_attest_container` | `attestation:attest` |
| PutEndorsement | `PUT /api/v1/attestation/endorsements/{name}` | `quicbaas_attestation_put_endorsement` | `attestation:provision` |
| ListEndorsements | `GET /api/v1/attestation/endorsements?kind=` | `quicbaas_attestation_list_endorsements` | `attestation:verify` |
| DeleteEndorsement | `DELETE /api/v1/attestation/endorsements/{name}` → 204 | `quicbaas_attestation_delete_endorsement` | `attestation:provision` |
| PutReferenceValues | `PUT /api/v1/attestation/reference-values/{name}` | `quicbaas_attestation_put_reference_values` | `attestation:provision` |
| GetReferenceValues | `GET /api/v1/attestation/reference-values/{name}` | `quicbaas_attestation_get_reference_values` | `attestation:verify` |
| ListReferenceValues | `GET /api/v1/attestation/reference-values` | `quicbaas_attestation_list_reference_values` | `attestation:verify` |
| DeleteReferenceValues | `DELETE /api/v1/attestation/reference-values/{name}` → 204 | `quicbaas_attestation_delete_reference_values` | `attestation:provision` |
| AppraiseQuote | `POST /api/v1/attestation/appraise-quote` | `quicbaas_attestation_appraise_quote` | `attestation:verify` |

`VerifyImageSignature` is an SDK method only. It turns an `ImageEndorsement`
(digest, signature, signer chain) into a `Verify` call, so it works on every
transport and needs `attestation:verify`.

The Admin role holds `attestation:provision` and `attestation:attest`; Admin and
Operator hold `attestation:verify`. All three are self-scoped: every verb acts on the caller's own
tenant. No request field names a tenant, so no caller, the system tenant
included, reaches another tenant's endorsements or reference values. A Verifier
verb called with no authenticated tenant is refused with 403 / `PermissionDenied`.
The embedded transport serves an in-process caller that names no tenant as the
system tenant.

## Bodies

REST uses JSON with byte fields base64-encoded. The embedded transport takes the Go
types below.

```json
// PUT /api/v1/attestation/endorsements/ak-ca
{"kind": "ak-root", "certificate_pem": "<base64 of the PEM>"}
// PUT /api/v1/attestation/reference-values/golden
{"signed_corim": "<base64 COSE_Sign1>"}
// POST /api/v1/attestation/appraise-quote
{"ak_certificate_pem": "…", "quote": "…", "signature": "…", "nonce": "…",
 "pcrs": {"0": "…", "7": "…"}, "event_log": "…", "reference_values": "golden"}
// → AttestationResult
{"verified": true, "cryptographic_failure": false, "baseline_source": "signed",
 "reference_values": "golden", "manifest_id": "corim-1", "signer": "…",
 "checks": [{"name": "ak-certificate", "outcome": "pass"}, {"name": "quote", "outcome": "pass"},
            {"name": "event-log", "outcome": "skipped", "reason": "no event log in evidence"},
            {"name": "baseline", "outcome": "pass"}],
 "appraised_at": "<RFC 3339 time>"}
```

`verify` takes `format`, `chain_pem` (a list, leaf first), `attested_key_der`,
`attestation_data` and `signature`, plus the optional `backend`,
`signature_algorithm`, `nonce`, `created_at`, `pcrs` and `options`. `verify-chain`
takes `chain_pem`, `format` and `options`. The options:

| Option | Meaning |
|---|---|
| `trusted_roots_pem` | Extra trust anchors for this call |
| `check_freshness`, `expected_nonce`, `freshness_window_seconds` | Freshness check; the window defaults to 300 seconds |
| `verify_pcrs`, `expected_pcrs` | Compare PCR values |
| `allow_self_signed` | Accept a chain with no trust anchor. For a lab or a simulator only |

With no `options`, freshness is checked and an unanchored chain is refused. With
`options`, freshness is checked only when `check_freshness` is true. The
answer reports `valid`, `chain_valid`, `signature_valid`, `freshness_valid`,
`pcrs_valid` and, on failure, `reason`. `freshness_valid` and `pcrs_valid` are true
only when that check was made and passed. `verify-chain` answers
`valid` and `reason`.

The MCP tools take a smaller, flat set of arguments:

- `quicbaas_attestation_verify`: `chain_pem` is one PEM bundle, leaf first. There is
  no `options` object: `check_freshness` and `allow_self_signed` are arguments, and
  `nonce` is also the expected nonce. Freshness is checked only when
  `check_freshness` is true. The tool takes no PCR values, extra trust anchors or
  freshness window.
- `quicbaas_attestation_verify_chain`: `chain_pem`, `format` and `allow_self_signed`.
- `quicbaas_attestation_attest_container`: no `nonce`.

### Endorsement kinds

| `kind` | Anchors | Takes |
|---|---|---|
| `ak-root` | attestation-key certificates | `certificate_pem` |
| `reference-signer` | the signers of reference values | `certificate_pem` or `public_key_pem` |
| `image-signer` | container image signatures | `certificate_pem` |
| `manifest-signer` | the signed cluster manifest | `certificate_pem` |

Send exactly one of the two. A certificate must be a CA certificate. A name has
1 to 253 bytes and no `/`; a second `PUT` replaces the record.

### Launch log

`appraise-quote` also reads `launch_log` (the node measurement log of a measured
launch) and `pcr_bank` (the bank the PCRs were quoted in, such as `sha256`), on
every transport. The result then has a `launch-log` check. Both fields are optional.
No CLI flag sends them.

`launch_log` is the `measurement_log` an attested launch returned, sent back
unchanged (MCP: the same JSON keys, with `base` and `measurement` in base64). Leave
it out when there is no log: a REST body with an explicit empty list still gets a
`launch-log` check.

### Answers and errors

MCP carries PEM as text and binary fields as base64; `pcrs` is an object of index
→ base64 digest. A list leaves out the signed CoRIM; `get` returns it. Evidence that fails appraisal is a successful call whose
result says `verified: false`; errors are reserved for unusable requests
(400 / `INVALID_ARGUMENT`), missing records (404 / `NOT_FOUND`) and an
unreachable store (503 / `UNAVAILABLE`).

### `reference_values` on container specs

`AttestContainer` and the orchestrator's `SpawnSession` carry
`reference_values` (Go `ReferenceValues`): the name of the tenant's stored
reference values the Verifier appraises the host quote against. It is required
at `attested` and above. Store the `ak-root` and `reference-signer` endorsements and the
reference values first; see
[architecture.md](architecture.md#tier-1-host-appraisal).

```json
// POST /api/v1/attestation/attest-container
{"image": "registry.example/agent@sha256:…", "trust_level": "attested",
 "reference_values": "golden"}
```

With the built-in runtime as the attestor, a host the Verifier does not verify makes
the call fail with an internal error (500 / `INTERNAL`). In process, that error
unwraps to `ErrHostNotVerified`, and to `ErrPCRMismatch` when a PCR diverged. With no attestor
on the server, the call answers unavailable (503 / `UNAVAILABLE`).

The response carries `measurement_log`, the log of every launch on the node, only
for a caller of the system tenant.

## Go SDK

```go
att := client.Security().Attestation()
att.PutEndorsement(ctx, &quicbaas.AttestationPutEndorsementRequest{Name: "ak-ca", Kind: quicbaas.AttestationEndorsementAKRoot, CertificatePEM: caPEM})
att.PutEndorsement(ctx, &quicbaas.AttestationPutEndorsementRequest{Name: "rvp", Kind: quicbaas.AttestationEndorsementReferenceSigner, CertificatePEM: rvpCAPEM})
att.PutReferenceValues(ctx, "golden", signedCoRIM)
result, err := att.AppraiseQuote(ctx, &quicbaas.AttestationAppraiseQuoteRequest{
    AKCertificatePEM: akPEM, Quote: attest, Signature: sig, Nonce: nonce, PCRs: pcrs, ReferenceValues: "golden",
})
```

Types: `sdk/go/client/attestation` (`Endorsement`, `ReferenceValues`,
`AppraiseQuoteRequest`, `AttestationResult`, …), aliased in the root package as
`Attestation*`. Evidence primitives for an embedder that appraises locally:
`sdk/go/xkms/evidence`. The root package has constants for `ak-root` and
`reference-signer`; pass the other two kinds as strings.

### Server options

| Option | Effect |
|---|---|
| `WithContainerAttestor` | Registers the attestor behind `AttestContainer` |
| `WithMeasuredLaunch` | Fills the same seam with the measured-launch runtime. The server refuses to start with both |
| `WithAttestationVerifier` | Delegates the eight Verifier verbs to the given verifier on every transport. The server refuses to start with it and `WithMeasuredLaunch` |

## Attested peers

`sdk/go/xkms` re-exports the go-xkms attested-peer verifier. It checks a TPM quote
that a peer presents on a TLS connection. It is a Go library with no route, method,
tool, CLI verb or permission.

| Names | Purpose |
|---|---|
| `NewPeerAttestationVerifier`, `PeerAttestationVerifier`, `WithPeerVerifierClock`, `PeerVerifierOption` | Build the verifier |
| `PeerEvidence`, `PeerPolicy` | What the peer presents; what the relying party requires |
| `PeerVerdict`, `PeerChecks`, `PeerClockInfo` | The outcome, each check, and the TPM clock fields |
| `PeerFailureClass`: `PeerFailureNone`, `PeerFailureAbsence`, `PeerFailureCryptographic` | Whether a claim was missing or false |
| `PeerPolicyError`, `PeerContextError`, `PeerChannelBindingError` | Typed errors |
| `PeerChannelBinding`, `PeerQualifyingData`, `PeerChannelBindingExporterLabel`, `PeerChannelBindingLength` | Bind the quote to the TLS session |
| `PeerTLSEvidence`, `PeerEvidenceFromTLS`, `PeerQualifyingDataFromTLS` | The same from a TLS connection |
| `PeerVerifyIDevID`, `PeerVerifyIAK`, `PeerIsIDevID`, `PeerIsIAK`, `PeerDevIDPolicy`, `PeerDevIDError`, `PeerDevIDPolicyError` | Check a device's TPM credentials. The two `PeerIs…` functions report the certificate's shape and are never an authorization |

Each name is an alias. Fields and behavior are in
[go-xkms: Attested peer API](https://github.com/automate-the-things/go-xkms/blob/main/docs/attested-peer/api.md).
