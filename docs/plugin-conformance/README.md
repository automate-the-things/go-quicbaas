# Plugin conformance

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

One command checks a built package against the contracts: manifest validity, a permission on every method, namespaces respected, refusal outside the grant, call-context checks, deadlines, and a restart. An upgrade and a removal are proven by rows `plugin-lifecycle` and `plugin-data`, which hold them in the host.

## Acceptance

One command gives a pass or a list of typed failures for a built package; the published result is signed and bound to the package digest

The result names who ran the suite and is signed by the runner. The admission policy says whose results count: by default ours for a package of ours, and the operator's own run at install for an outside publisher's. A publisher's own result is its claim and never counts

The result's signature scheme is an identified parameter, per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); default envelope: DSSE

Depends on `plugin-kit`, `plugin-admission` and `plugin-lifecycle`

Plan: [plans/3572.md](../plans/3572.md)
