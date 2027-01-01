# Multi-Tenancy — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/multi-tenancy/`.

go-qrdb owns tenant identity, isolation, barriers, data encryption keys and
engine quotas. QuicBaaS adds what is specific to its own product: tenant
settings, IAM limits for policies and apps, and projects. The engine's design
is in go-qrdb's
[multi-tenancy architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/multi-tenancy/architecture.md);
this page covers only what QuicBaaS puts on top of it.

## Ownership boundary

| Capability | Owner |
|---|---|
| Tenant identity, name, timestamps | go-qrdb tenant service |
| Isolation type, entitlements, per-tenant barrier and data key | go-qrdb tenant service |
| Engine quotas and their enforcement | go-qrdb tenant service |
| Enable-encryption migrations | go-qrdb node |
| `TenantSettings` (MFA policy, display name, named networks and similar) | QuicBaaS IAM (`pkg/iam`) |
| `MaxPolicies` and `MaxApps` | QuicBaaS IAM |
| Federation, OIDC apps, MFA, policies | QuicBaaS IAM |
| Projects | QuicBaaS orchestration (`pkg/orchestration`) |

The tenant manager in `pkg/iam` is a second implementation beside go-qrdb's.
The `multi-tenancy` row of the [SPEC](../SPEC.md) plans its removal.

## Tenant lifecycle

### Create

`TenantManager.CreateTenant` (`pkg/iam/tenant.go`):

1. Validates the name, the settings and the tenant ID, generating an ID when
   none is given, and refuses an ID that exists.
2. Stores the IAM tenant record, marked unfinished. `MaxPolicies` defaults to
   1000 and `MaxApps` to 100.
3. Creates the tenant in go-qrdb with its isolation type, then applies the
   engine quotas and entitlements the request carries.
4. Seeds the built-in roles and the tenant's prompt set.
5. Clears the mark. The tenant can be used from here on.
6. Notifies its observers, which create the default provider accounts.

A create without an ID gets a generated one, which no retry can name. It makes
the go-qrdb tenant before the record, and the record carries no mark.

A leader election that interrupts a create with a caller-supplied ID keeps the
ID, and the same request sent again finishes the tenant. When the election
interrupted the engine create, that request and a deletion are refused for up to
one minute first, because the engine may still make the tenant. Every other failure
rolls the create back. go-qrdb retires the ID of a deleted tenant for good, so
an ID whose engine tenant was made and rolled back is retired; an ID whose
engine tenant was never made stays free. Until the creation or a deletion has
finished, every tenant list shows the tenant with its state. "Retrying a
create" and "Engine tenants" under
[Tenants](../iam/api.md#tenants) have the rules.

### Provision

Provisioning creates the tenant, its Admin role and its first admin in one
call. It accepts only `prefix` isolation: the other types keep the tenant's IAM
behind a barrier that is sealed until the tenant admin initializes it. See
[user.md](user.md#provision-a-tenant-with-its-first-admin).

### Delete

Deletion marks the IAM record `deleting` first. It then removes the tenant's
users, its prompts, its data key and database, the go-qrdb tenant, and the
tenant's roles, policies, apps and sessions. The IAM record goes last, so a
deletion that stops part-way leaves the tenant listed, and sending it again
finishes the removal.

## Tenant isolation modes

The isolation type is a string set when the tenant is created. go-qrdb defines
and enforces the modes.

| `isolation_type` | Barrier | Storage |
|---|---|---|
| `prefix` (the default) | The shared system barrier | Shared; separated by key prefix |
| `barrier` | The tenant's own, over its IAM data | Shared |
| `volume` | The tenant's own, over all its data | The tenant's own data directory and single-node Raft host |
| `raft` | The tenant's own | A dedicated Raft group per database |

A tenant with its own barrier needs a volume pool. A server with a data
directory has one by default.

## Tenant entitlements

Entitlements say which engine features a tenant may use. They are set at
creation (`engine_entitlements`) or later with
`PATCH /api/v1/tenants/{tenant_id}/entitlements`.

| Field | Controls |
|---|---|
| `allowed_isolation_modes` | Isolation types the tenant may use |
| `allowed_barrier_modes` | Seal strategies the tenant's barrier may use. Empty allows `none`, `passphrase` and `shamir`; hardware and cloud strategies must be named |
| `allow_dedicated_raft` | `raft` isolation |
| `allow_volume_storage` | `volume` isolation |
| `allow_system_managed_barrier` | A barrier managed by the system |
| `allow_dedicated_wal` | Dedicated WAL groups |

A tenant enable-encryption request is checked in this order:

1. A tenant without its own barrier is refused with
   `ErrSharedBarrierImmutable` (403).
2. A target strategy outside `allowed_barrier_modes` is refused with an
   `EntitlementError`.

The quota fields are listed in
[engineering.md](engineering.md#tenant-entitlements-and-quotas).

## Where tenant records live

IAM and orchestration records (projects, agents, tasks, sessions) go through a
tenant-routed store (`pkg/server/tenant_kvstore.go`). It asks go-qrdb for the
store of the tenant bound to the context:

- a tenant with its own barrier gets that barrier's store, and a sealed barrier
  fails the operation;
- a `prefix` tenant and the system tenant get the shared store;
- a node that can serve no store for the tenant answers
  `ErrTenantStoreUnavailable`.

The other services add a tenant prefix to their storage keys. The table in
[engineering.md](engineering.md#service-coverage) names the prefix per service.

## Databases after a restart

With `databases.enabled`, the server opens every database found under
`databases.data_dir` (default: `databases` inside `storage.data_dir`). A
database that fails to open is logged as a warning and does not stop the
server.

## Encryption at rest

QuicBaaS adds no encryption of its own to agent session events. They are
encrypted by the go-qrdb barrier of the store that holds them. To let a tenant
make its own records unreadable, give it its own barrier: while that barrier is
sealed, no operator without the tenant's credential can read the data. See
go-qrdb's
[tenant data key](https://github.com/automate-the-things/go-qrdb/blob/main/docs/tenant-dek/architecture.md)
and
[barrier and seal](https://github.com/automate-the-things/go-qrdb/blob/main/docs/barrier-seal/architecture.md)
pages.

## Vector namespaces

The vector service adds the caller's tenant to every namespace name, so one
tenant cannot address another's namespaces. Storage and encryption of vectors
are go-qrdb's:
[vectors](https://github.com/automate-the-things/go-qrdb/blob/main/docs/vectors/architecture.md).

## KMS key policies

Each key in QuicBaaS's KMS service can carry a policy of allowed principals and
operations. It is stored under `kms:policy:<keyID>` and checked inside the
service. Each key use is recorded in the node's audit log
([key-use records](../audit-logging/engineering.md#key-use-records)). The check belongs to that service and is not a go-qrdb authorization decision. The `kms` row of the
[SPEC](../SPEC.md) plans the removal of the whole service; key management is
go-xkms's:
[key management](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/architecture.md).

## Related pages

- [KMS architecture](../kms/architecture.md)
- [Embedding providers](../embeddings/user.md)
- [Database API](../data-services/api.md) and [CLI](../data-services/cli.md)
