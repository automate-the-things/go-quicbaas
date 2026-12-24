# Plugin kit

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

`sdk/go/plugin` is what a plugin author imports: manifest types and validation, a host client configured from the unit's host socket and identity files, a server helper that verifies the call context, a reconciler helper and the remote-handler worker, with a test harness that runs a plugin against an in-process host.

## Acceptance

`sdk/go/plugin` builds a plugin that passes the conformance suite using only `sdk/go` imports; the harness runs it against an in-process host with no privileges; the reference plugin passes on every merge

An architecture test in the kit's template refuses an import outside `sdk/go`; the contract protos are published as their own versioned artifact, so a plugin in another language needs only gRPC over a Unix socket or TCP with mutual TLS, the identity files, the call-context token and the notify-socket readiness line

`quicbaas plugin init`, `plugin run` (against an all-in-one node), `plugin package` and `plugin conformance`

Depends on `plugin-manifest`, `plugin-host`, `plugin-call-context`, `plugin-kinds` and `plugin-events`
