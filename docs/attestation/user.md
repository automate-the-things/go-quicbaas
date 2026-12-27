# Attestation — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> What it is for and how to use it. Feature folder: `docs/attestation/`.

The Verifier answers one question for a relying party: *is this TPM-backed
host in a state someone trustworthy signed off?*

## Before you start

- A running server, and credentials with the Admin role to store endorsements and
  reference values. The Operator role can appraise and read.
- The CA certificate that issued the hosts' attestation-key certificates.
- A CoRIM of expected PCR digests, signed by your reference-value provider, and
  the provider's CA certificate.

## Appraise a host

1. **Endorse** the attestation-key CA (`ak-root`) and each reference-value
   provider (`reference-signer`).
2. **Publish reference values**: the provider signs a CoRIM listing the
   expected PCR digests; store it under a name (one per platform profile, say).
3. **Appraise** each quote the attester sends against that name. Act on the
   result: `verified` admits the host; `cryptographic_failure` means evidence
   was forged and the host should be quarantined; anything else (an absent
   check) means the evidence was incomplete and the host is denied service
   until it attests properly.

The Verifier never learns a baseline from a device. If no endorsed, signed
reference values match, the host does not verify.

```bash
quicbaas attestation endorsement put ak-ca --kind ak-root --certificate ak-ca.pem
quicbaas attestation endorsement put rvp --kind reference-signer --certificate rvp-ca.pem
quicbaas attestation reference-values put golden --corim golden.corim
quicbaas attestation appraise-quote --ak-cert ak.pem --quote quote.bin --signature quote.sig \
  --nonce <hex> --pcr 0=<hex> --pcr 7=<hex> --reference-values golden --output json
```

Two more endorsement kinds serve measured launches: `image-signer` for the CA that
signs container images and `manifest-signer` for the CA that signs the cluster
manifest.

## Troubleshooting

A check that did not pass carries a reason. The common ones:

| Check reports | Meaning | Fix |
|---|---|---|
| `ak-certificate` absent: no `ak-root` endorsement is stored | Nothing to chain the AK certificate to | Endorse the AK CA as `ak-root` |
| `baseline` absent: reference values "…" not found | No reference values stored under that name | Publish them, or pass the right `--reference-values` |
| `baseline` absent: reference values are no longer endorsed | The `reference-signer` that signed them was deleted or rotated away | Store the new signer's endorsement, then re-publish |
| `baseline` absent: quoted PCR set differs | The quote covers other registers than the reference values list | Quote the registers the reference values name |
| `event-log` skipped | No event log was sent; this does not fail the host | Send one with `--event-log` to check it |
| any check `forged` | Evidence was present and wrong | Quarantine the host |

`appraise-quote` exits 0 when the appraisal completes, even when the host does
not verify: read `verified` from the output.

`reference-values put` is refused when no `reference-signer` endorsement verifies the
signature, or when the CoRIM holds no PCR values. Store the signer's endorsement
first.

## Check a peer on a TLS connection

A Go application can also verify the TPM quote that a peer sends over their TLS
connection:

1. Give the peer a fresh nonce. The peer quotes over the value derived from the
   nonce and the TLS session.
2. Collect the peer's evidence and pair it with the connection.
3. Verify it against your policy, and read the verdict. A missing claim is grounds
   to deny service; a false one is grounds for quarantine.

This runs inside your application and has no command. See
[Attested peers](api.md#attested-peers) for the names and
[go-xkms: Attested peer guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/attested-peer/user.md) for a walk-through.
