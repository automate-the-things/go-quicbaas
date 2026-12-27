# Service principals

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-25
> Conflicts with this document are defects. Fix them here first.

**Planned, not built.** The [SPEC.md](../SPEC.md) row `service-principals` is
`planned`, and nothing under Scope is on main: go-quicbaas has no service
principal record and no install step that makes one, and its key rotation and
secret rotation act under a system context made in code
(`auth.NewSystemContext`).

## Scope

The design the row builds: every service in go-quicbaas is a service principal record: go-quicbaas's own service, each service outside the core, an OAuth client, a service a tenant deploys, and a plugin. None is identified or granted in code. The install step makes each built-in service's principal and role from the declaration inside the signed release: exactly that list, for exactly the service it names, by a caller that needs only the permission to install. That holds only for a release signed by the deployment's pinned release-signing identity: a declaration with no signature or under any other key is refused and audited, and one older than the declaration already applied is refused. At first boot the declarations travel in the signed seed, which the init step writes and signs locally only where none is supplied and no seed trust is pinned, outside go-qrdb's strict posture; a pinned seed trust is never replaced, and the local key signs that seed and no install declaration. A plugin's principal is made when the plugin is enabled, with the permissions of the one who enables it. A plugin has one principal for each tenant that enabled it, given authority only by the plugin host from the signed grant and usable only on the plugin channel. The record itself is go-qrdb's (`service-principals`).

## Acceptance

The acceptance is the row `service-principals` in [SPEC.md](../SPEC.md).

Plan: [plans/4027.md](../plans/4027.md)
