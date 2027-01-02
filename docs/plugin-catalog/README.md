# Plugin catalog

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

The catalog is the tenant-visible list of installed and available packages. A tenant administrator enables a plugin for their tenant from it; the catalog, like every permission prompt, is a core screen.

## Acceptance

This feature is done when all of the following hold.

The catalog lists each installed and available package with publisher, verification status, requested capabilities, contract versions and conformance result, and never lists one the admission policy refuses

Available packages come from sources. A source is a list of packages (address, versions by digest, publisher, summary), published and signed as a package is (go-xkms `package-signing`): by its publisher's key, under a publisher certificate go-xkms verifies, with an entry in the transparency log. The operator adds a source by naming its publisher; a private source is a publisher under the deployment's own CA. No list is verified under a bare key, and go-quicbaas verifies no signature itself. Our own source is known to the build by its address and its publisher and is off until the operator turns it on; nothing is fetched from a source that is off. A source that is on is fetched by a control-plane member

An operator sees every source's entries and everything installed; a tenant's administrator sees the installed packages it may enable, each with its request in full. A denied digest and a held plugin are not offered

Verification status states who the publisher is, never that the code is safe; a conformance pass states that the protocol is kept, never that the code is safe

Acceptance: tests show a list with a bad signature, a list signed by a publisher other than the one its source was added with, and a list with no transparency-log entry each showing nothing; a deployment with no source on making no outbound call for the catalog; an entry admission refuses never listed

Seam: go-xkms `package-signing`

Depends on `plugin-admission`, `plugin-conformance` and `plugin-revocation`

Plan: [plans/3573.md](../plans/3573.md)
