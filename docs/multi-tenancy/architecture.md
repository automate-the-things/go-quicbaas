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

A create with a caller-supplied ID keeps the ID when its outcome is unknown:
after a leader election, and after a deadline or a cancellation that go-qrdb
itself reports for its create. The ID is also kept when the server cannot store
how far the create is. The same request sent again finishes the tenant. When the
outcome of the go-qrdb create is unknown, that request and a deletion are
refused with `409` for up to one minute first, because go-qrdb may still make
the tenant. Every other failure rolls the create back, and so does a caller that
cancels its request or whose deadline passes. go-qrdb retires the ID of a deleted tenant for good, so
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

Deletion marks the IAM record `deleting` first. It then removes, in this order:

1. The tenant's users.
2. Its prompts.
3. The built-in roles, when the creation had not finished or the deletion is
   repeated.
4. What the tenant's own store holds, such as roles, apps and sessions, except
   its access policies.
5. Its data key, then its database.
6. The go-qrdb tenant, and the access policies with it.
7. What is held about the tenant outside its own store.
8. The IAM record.

A deletion that stops part-way leaves the tenant listed, and sending it again
finishes the removal. Once step 4 is done, a repeated deletion starts at step 5,
because the tenant's own store may not open any more. A second deletion is
refused with `409` while the first one still works, and for up to five minutes
after the node that ran the first one was lost.

The access policies apply until step 6. "Access while a delete is unfinished"
under [Tenants](../iam/api.md#tenants) says what holds when they cannot be
loaded.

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

## Work for a sealed tenant

A tenant whose key its owner holds serves like any other once it has been
opened, also while the owner is away. After a restart of its nodes, or after a
seal, it is sealed and stays sealed until a holder opens it, and nothing on the
system side can. This section is the one rule for what QuicBaaS does for tenants outside a tenant's own request: scheduled jobs,
controllers, recovery, upgrades and deletions. The plan of each feature states
its own part and refers here.

When go-qrdb seals a tenant it stops that tenant's stores, and a call that
needs them is refused with go-qrdb's typed sealed error. The stores of the
other tenants keep serving. The seal stops no workload:

| Subject | While the tenant is sealed |
|---|---|
| A unit that runs | It goes on as it was admitted, with the secrets and credentials it was given. QuicBaaS does not stop it, restart it or mark it failed because of the seal. Its calls that need the tenant's store are refused as `sealed` |
| A credential the unit holds | It is valid until its own end. One whose renewal needs the tenant's store is renewed when the tenant opens |
| A start, a move or an upgrade that needs a secret, a key or a grant of the tenant, the start after a restart of the unit's node among them | It waits |
| A scheduled act in the tenant | It waits, and runs once when the tenant opens, however many times it was due |

- **Sealed is a state of its own.** Work that meets a sealed tenant is recorded
  as waiting, with the state `sealed` and the time since when. The tenant is
  not counted as empty, done, failed or absent. Any other failure to reach a
  store stays an error.
- **One sealed tenant changes nothing for the others.** Work that walks over
  tenants goes on to the next one, and does not stop, fail or roll back what it
  did for another.
- **The work is done at the next opening**, whichever verb or sign-in opened
  the tenant: the observers of `pkg/service/tenant_unseal_hooks.go` start it. It
  runs once in a cluster. A later pass that finds the tenant open does what an
  interrupted one left.
- **What takes access away comes first.** A name that left the tenant, a cut or
  a revocation is applied before a request of the tenant that depends on it is
  served. Everything else runs after the opening, which does not wait for it.
- **An act that destroys is not complete while a tenant waits for it**, and its
  report names the tenants that wait.
- **The system side sees the tenant, the kind of work and since when.** That
  record holds no content of the tenant and no name the tenant chose, except a
  name the deployment answers for in public, such as a zone's.
- **The tenant's administrators are told at the opening.** The tenant's audit
  trail gets what waited, since when, and what ended in the meantime, and the
  feature's own read verbs show it.
- **Deleting a tenant needs no opening.** Its stores are destroyed unread.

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
