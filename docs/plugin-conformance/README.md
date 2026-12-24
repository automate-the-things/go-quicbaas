# Plugin conformance

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

One command checks a built package against the contracts: manifest validity, a permission on every method, namespaces respected, refusal outside the grant, call-context propagation, restart and upgrade behaviour, and an uninstall that leaves nothing.

## Acceptance

One command gives a pass or a list of typed failures for a built package; the published result is signed and bound to the package digest

The result's signature scheme is an identified parameter, per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); default envelope: DSSE

Depends on `plugin-kit` and `plugin-lifecycle`
