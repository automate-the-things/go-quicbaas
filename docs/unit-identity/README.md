# Unit identity

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Identity and secrets on evidence. A unit instance receives its x509-SVID (`spiffe://<tenant>/svc/<name>.<namespace>`) and the secrets it references only when go-xkms appraises the node's evidence and finds that instance's launch measurement in the node's log. go-xkms provides `attested-workload-identity` and `attested-key-release`; this row is the node agent's consuming side.

## Acceptance

The node agent obtains a unit instance's x509-SVID and the secrets it references only through go-xkms attested release bound to that instance's launch measurement; a node whose evidence does not hold that measurement gets neither

Seam: the consuming side of go-xkms `attested-workload-identity` and `attested-key-release`
