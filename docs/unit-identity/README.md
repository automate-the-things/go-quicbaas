# Unit identity

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Identity and secrets on evidence. A unit instance receives its x509-SVID (`spiffe://<tenant>/svc/<name>.<namespace>`) and the secrets it references only when go-xkms appraises the node's evidence and finds that instance's launch measurement in the node's log. go-xkms provides `attested-workload-identity` and `attested-key-release` and owns the two contracts this row consumes: the evidence and key-release protocol (go-xkms `docs/attested-key-release/engineering.md`) and the workload identity contract (go-xkms `docs/attested-workload-identity/engineering.md`). This row is the node agent's consuming side.

## Acceptance

The node agent obtains a unit instance's x509-SVID and the secrets it references only through go-xkms attested release bound to that instance's launch measurement, per the evidence and key-release protocol (go-xkms `docs/attested-key-release/engineering.md`) and the workload identity contract (go-xkms `docs/attested-workload-identity/engineering.md`); a node whose evidence does not hold that measurement gets neither

A native unit and a Pod receive the same identity at the same path in the unit

Seam: the consuming side of go-xkms `attested-workload-identity` and `attested-key-release`

Key types, the release wrap and the evidence-binding hash are identified parameters of those two contracts, negotiated per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); this row fixes none
