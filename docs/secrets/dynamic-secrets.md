# Dynamic secrets and credential leases

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The lease subsystem behind `Security().DynamicSecrets()`: where its state
> lives, and what a lease does and does not enforce. Verbs and permissions are
> in [api.md](api.md#dynamic-secrets).

## Where lease state lives

Lease state lives in the embedded qrdb node, reached through
`interfaces.KVStore`. `pkg/lease` and the dynamic-secrets handler
(`service.NewDynamicSecretsHandler`) take that interface. A unit test passes
an in-memory store.

| Property | Why a lease needs it |
| --- | --- |
| Durable | A lease must outlive the process holding the credential it governs. |
| Replicated | A revocation holds on every node. |
| Barrier-encrypted at rest | Lease metadata has the same protection as every other record. |
| Tenant-routed | One tenant's leases are not in another's keyspace. |

## Revocation is a tombstone

`lease.Manager.RevokeLease` sets `RevokedAt` and persists the record; it does
not delete it.

- `Validate` refuses a revoked lease with `LeaseRevokedError`, which carries
  the revocation time.
- Revoking an already-revoked lease keeps the first revocation time. Revoking
  an absent lease succeeds and does nothing.
- `ReapExpired` purges a tombstone once the tombstone retention has passed
  (`DefaultTombstoneRetention`, 24h).

## Revocation tears down the credential

`RevokeLease` first asks the generator that produced the credential to undo it
(`credentials.CredentialGenerator.Revoke`), and only then marks the lease. If
the generator fails, the lease stays `active`, the caller sees the error, and a
retry converges.

The teardown reads the lease's own metadata, `credential_id` and `generator`,
which `GenerateCredential` writes there.

| Case | Result |
| --- | --- |
| Lease has no `credential_id` (for example an account credential delivery grant) | The lease is revoked; nothing else is done. |
| Credential record already gone | The lease is revoked. |
| Generator no longer registered | The lease is revoked, the credential record is kept, and a warning is logged. |
| Lease does not exist, or is already revoked | Nothing is done. |
| Another teardown of the same credential is running | The call fails with a conflict and the lease stays active; retry it. |
| Generator refuses the teardown | The call fails and the lease stays active. |

## Expiry tears down the credential

`NewDynamicSecretsHandler` sets the lease manager's expire hook
(`lease.Manager.SetExpireHook`). `ReapExpired` calls it for each expired lease
before it writes the tombstone. The hook runs the same teardown as
`RevokeLease`, in the tenant the pass runs for. `GenerateCredential` records the
tenant in the lease metadata as `tenant_id`, and the hook refuses a lease that
names another tenant than the pass. A failed teardown leaves the lease in place,
not revoked, and the next pass retries it.

## Enforcement

- `GetLease` returns the record in whatever state it is in. Do not authorize on
  its result.
- `Validate` returns the lease only while it is active, and otherwise returns
  `LeaseNotFoundError`, `LeaseRevokedError` or `LeaseExpiredError`.

Expiry is decided from the record's own `ExpiresAt`, not by the sweep: a lease
that has lapsed is refused even before a sweep has visited it. `ReapExpired`
(run on a ticker by `StartExpirationLoop`) turns lapsed leases into tombstones
and purges old tombstones. `ReapExpired` is exported and synchronous.

`StartExpirationLoop` runs with no tenant and so covers the system store. The
server runs a second loop (`runTenantLeaseReaper`) that makes one pass for each
tenant. Both run every `DefaultExpirationCheckInterval` (10s).

## Wiring

`Server.startDynamicSecrets` (`pkg/server/lifecycle_dynamic_secrets.go`) runs
after `startService` and before `startOrchestration`, which leases the agent
pool's credential deliveries through the same lease manager. No config flag
turns it on or off.

A server with no durable store leaves the capability unconfigured.

`Server.LeaseManager()` returns the one lease manager in the process. The
account credential leaser uses it, so every lease is in one keyspace, listed by
one `ListLeases` and revoked by one `RevokeLease`.

### Generators

`composeDynamicSecrets` builds a `credentials.GeneratorRegistry`.
`startDynamicSecrets` registers one generator in it, type `credential`
(`pkg/credentials/credstore`), when the node has a credential service (seal
enabled). Without one, `CreateRole` refuses the type as "generator not found".

A `credential` role takes two optional config keys:

| Key | Values | Default |
| --- | --- | --- |
| `length` | bytes, 16 to 1024 | 32 |
| `encoding` | `base64` (URL-safe, no padding) or `hex` | `base64` |

`pkg/credentials/database` has `postgres` and `mysql` generators. They need a
`DBConnector`, and this repository has no production one, so they are not
registered; `CreateRole` refuses those types with "generator not found".

Leases, renewal, revocation and listing work with an empty registry.

### Secret material lives in go-qrdb

The `credential` generator writes the secret it mints to go-qrdb's
barrier-backed credential store as `dynamic-<credential_id>`: in the caller's
tenant's store for a tenant call, and in the system credential store for a call
bound to the system tenant. A tenant with no registered, unsealed barrier is
refused; the call never falls back to the system store. The tenant's credential
service is built on every call, because a rekey can replace a tenant barrier.

The secret is returned once, in the generate response, as `Data["value"]` next
to `Data["reference"]`. It is never written to the dynamic-secrets record (the
generator is a `credentials.MaterialKeeper`), never put in a lease, and never
logged.

A consumer resolves it as `credential://dynamic-<credential_id>` through the
server's secret registry, in the tenant it was generated in. Every read checks
the lease, so the value cannot be read once the lease has expired or is revoked.
Revoking or expiring the lease also deletes it from the credential store, unless
a different value has since been stored under that name.

## Related

- [architecture.md](architecture.md): the secrets engine
- [../accounts/architecture.md](../accounts/architecture.md#delivery-leases):
  the credential delivery lease, which uses this subsystem
