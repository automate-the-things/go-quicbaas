# Plugin conformance

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

One command checks a built package against the contracts: manifest validity, a permission on every method, namespaces respected, refusal outside the grant, call-context propagation, restart and upgrade behaviour, and an uninstall that leaves nothing.

## Acceptance

This feature is done when all of the following hold.

One command gives a pass or a list of typed failures for a built package; the published result is signed and bound to the package digest

The result names who ran the suite and is signed by the runner. The admission policy says whose results count: by default ours for a package of ours, and the operator's own run at install for an outside publisher's. A publisher's own result is its claim and never counts

The result's signature scheme is an identified parameter, per the cryptographic agility contract (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)); default envelope: DSSE

Depends on `plugin-kit`, `plugin-admission` and `plugin-lifecycle`

Plan: [plans/3572.md](../plans/3572.md)
