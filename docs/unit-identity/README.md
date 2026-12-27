# Unit identity

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3539](../plans/3539.md).

## Scope

Identity and secrets on evidence. A unit instance receives its x509-SVID (`spiffe://<tenant>/svc/<name>.<namespace>`) and the secrets it references only when go-xkms appraises the node's evidence and finds that instance's launch measurement in the node's log. go-xkms is to provide `attested-workload-identity` and `attested-key-release` and owns the two contracts this feature consumes: the evidence and key-release protocol (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)) and the workload identity contract ([go-xkms workload identity](https://github.com/automate-the-things/go-xkms/blob/main/docs/workload-identity/engineering.md)). This feature is the node agent's consuming side.

## On main

- A deploy issues the service's x509-SVID and its TLS certificate, and the launcher delivers both to the container as files named by `QUICBAAS_SVID_FILE` and `QUICBAAS_TLS_FILE`.
- The identity has the form `spiffe://<trust domain>/tenant/<tenant>/svc/<name>.<namespace>`.
- Neither waits for the node's evidence: attested release is what this feature adds.

## Acceptance

This feature is done when all of the following hold.

The node agent obtains a unit instance's x509-SVID and the secrets it references only through go-xkms attested release bound to that instance's launch measurement, per the evidence and key-release protocol (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)) and the workload identity contract ([go-xkms workload identity](https://github.com/automate-the-things/go-xkms/blob/main/docs/workload-identity/engineering.md)); a node whose evidence does not hold that measurement gets neither

A native unit and a Pod receive the same identity at the same path in the unit

Seam: the consuming side of go-xkms `attested-workload-identity` and `attested-key-release`

Key types, the release wrap and the evidence-binding hash are identified parameters of those two contracts, negotiated per the cryptographic agility contract (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)); this feature fixes none
