# Secrets — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Design, component boundaries and data flow.

## Components

- **Transports**: REST, gRPC (also on the Unix socket) and MCP serve the
  secrets service; QUIC clients send REST over HTTP/3. See [api.md](api.md).
- **Secrets service** (`pkg/service`): tenant scoping, authorization checks,
  Ensure and scheduled rotation.
- **Manager and backends** (`pkg/secrets`): versioning, pruning, and the
  storage backends below.
- **Storage**: the embedded go-qrdb node. Replication and consistency are
  go-qrdb's; see the
  [go-qrdb docs](https://github.com/automate-the-things/go-qrdb/blob/main/docs/).

## Encryption

The server stores secrets through `KVBackend` (`pkg/secrets/kv_backend.go`) in
the embedded node's platform shard. The node's seal barrier encrypts them at
rest; `KVBackend` adds no encryption of its own. Without a configured seal
the manager refuses to store, read or list a secret: see
[engineering.md](engineering.md#the-seal-is-required).

`EncryptedBackend` (`pkg/secrets/encrypted_backend.go`) is a library backend
that the server does not use. It encrypts each version
with an AEAD algorithm ([api.md](api.md#encryption-options)) under a key
identifier that is either a data-encryption key ID (`dek:global`,
`dek:tenant:<id>`, `dek:tenant:<id>:db:<name>`) or a go-xkms key ID. Key
storage and backends are go-xkms's; see the
[go-xkms docs](https://github.com/automate-the-things/go-xkms/blob/main/docs/backends/README.md).

Each entry `EncryptedBackend` stores is JSON with the fields `key_identifier`, `key_version`,
`algorithm`, `nonce`, `ciphertext`, `tag`, `aad`, `encrypted_at`,
`metadata`, `version` and `deleted`, among others.

## Versioning

The backend assigns the version number of every write, and the secrets
service reports that number. The service never computes one from the size
of the history: a number is never reused, so once a version is removed the
history can have gaps and the next write is still past every version the
backend ever assigned. Concurrent writers to one secret each get their own
version. A manager that cannot report the version of a write, or a read
that carries none, is an internal error.

### Concurrent Writers

The internal KV backend (`pkg/secrets/kv_backend.go`) keeps each version
under `_qb/secrets/<path>/v/<N>` and names the current one in a pointer at
`_qb/secrets/<path>/current`. When the injected store arbitrates guarded
writes (`PutIfAbsent`, `CompareAndSwap`, `CompareAndDelete`, as the server's
store does), every pointer write is conditional on the exact pointer bytes
the writer read:

- the first Store of a path is `PutIfAbsent`;
- Store, soft Delete and Rollback are `CompareAndSwap`;
- Destroy is `CompareAndDelete`.

A writer whose read went stale fails with `ErrWriteConflict`, removes the
version entry it reserved, and leaves the winner's write in place; retrying
re-reads the pointer. On a store without these verbs the pointer write is
unconditional, so run exactly one writer process per shared store.

**Across nodes.** The server's store (`pkg/server/secrets_kvstore.go`) keeps
each secret in the store of the tenant its path names, and a platform secret
in the system tenant's. It forwards the guarded verbs to that store in
go-qrdb, which decides each condition inside the replicated store. Every node
of a cluster writes a secret through the same store, so the arbitration above is cluster-wide: writers on
different nodes racing on one secret each get a distinct version or
`ErrWriteConflict`, never a lost or shared version.
`TestKVBackend_TwoNodesArbitrateConcurrentWrites` races writers on two
backends sharing one arbitrating store and checks exactly that, and that
both nodes then read the same history.

## Two implementations

- **go-qrdb's barrier and credentials** own encryption at rest, and the
  secret references and dynamic secrets that resolve through them
  ([engineering.md](engineering.md), [dynamic-secrets.md](dynamic-secrets.md)).
- **QuicBaaS's own encrypted secrets backend** (`pkg/secrets`:
  `EncryptedBackend`, the encryptor and its data-encryption keys) is not used
  by the server, which stores secrets through `KVBackend` over the barrier.
  New secret
  capabilities go to go-qrdb's side; changes to this backend are fixes.

## Security model

### Tenant Scoping and Authorization

Every secret is stored under the tenant that owns it. `secretsTenantScopedID`
(`pkg/service/secrets_tenant.go`) maps a secret path to
`tenant/<tenantID>/<path>` for a tenant caller and leaves it unprefixed for
the system tenant, whose scope is the platform itself rather than a namespace
literally named `system`.

**One resolver decides the namespace.** `secretsScopedTenant` reconciles the
tenant bound to the request context with the tenant a request names in its
`tenant_id` field. `StoreSecret` and `EnsureSecret` — the only two requests
that carry a tenant — and `GetSecret`, the read they must agree with, all
resolve their namespace through it, so a write and a read can never land in
different namespaces for the same request. The rule is that a request may name
only its own tenant:

| caller | `tenant_id` | result |
|---|---|---|
| tenant T | omitted | stored under T |
| tenant T | `T` | stored under T |
| tenant T | `U` | refused, `403` |
| system | omitted | stored in the platform namespace |
| system | any tenant | refused, `403` |


`tenant_id` selects the storage namespace only. It does not change how the
value is encrypted.

**Permissions.** Every transport is authorized with go-qrdb's
`secrets:read` / `secrets:write` / `secrets:delete` / `secrets:list`, which go-qrdb registers `ScopeTenantOnly` and already grants to the built-in Admin role. `ScopeTenantOnly` admits a request
only when the identity is not in the system tenant and the identity's tenant
equals the request's target tenant — so the policy decision point establishes
the same invariant the service enforces, and the platform operator is
deliberately not able to read or write a tenant's secrets through the API.

These routes must **not** carry `credentials:*`. That family guards qrdb's
named-credential store, which has no tenant namespacing and is therefore
registered `ScopeCross` — system tenant only. Authorizing the tenant vault
with it would deny every tenant identity.

**One grant per operation, whichever transport carries it.** The vault is
reachable on every transport and each has its own gate, so the same operation
is mapped onto the same permission in each of the three tables:

| operation | permission | REST | gRPC / Unix | MCP |
|---|---|---|---|---|
| enumerate names | `secrets:list` | `GET /api/v1/secrets/` | `ListSecrets` | `quicbaas_secrets_list` |
| read a value, a version, a prefix or a watch | `secrets:read` | `GET /api/v1/secrets/*`, `secrets-prefix/*`, `secrets-versions/*`, `secrets-watch/*` | `GetSecret`, `GetSecretVersion`, `ListSecretVersions`, `GetSecretsByPrefix`, `WatchSecretsByPrefix`, `GetRotationPolicy` | `quicbaas_secrets_get`, `_get_prefix`, `_versions`, `_watch`, `_get_rotation_policy` |
| any mutation | `secrets:write` | `POST /api/v1/secrets/*`, `PUT /api/v1/secrets/*` | `StoreSecret`, `EnsureSecret`, `RotateSecret`, `RollbackSecret`, `UpdateSecretStatus`, `SetRotationPolicy` | `quicbaas_secrets_store`, `_ensure`, `_rotate`, `_rollback`, `_update_status`, `_set_rotation_policy` |
| removal | `secrets:delete` | `DELETE /api/v1/secrets/*` | `DeleteSecret` | `quicbaas_secrets_delete` |

`list` is the names-only enumeration; anything that returns secret material or
its metadata is `read`. The two rotation-policy verbs have no REST route of
their own and take read / write of the policy sub-resource on the same family.


### Rotation policies are performed

`SetRotationPolicy` writes the policy into the secret's metadata
(`rotation_enabled`, `rotation_interval`, `rotation_next`,
`rotation_retain_versions`). The `secrets.rotation` scheduler system job
(`pkg/scheduler/handlers/secrets_rotation.go`, `pkg/service/secrets_rotation.go`)
performs it: on each scan the job lists every tenant's secrets and,
for each enabled policy whose `rotation_next` has passed:

- writes a new value as a new version, generated by the `SecretSpec` the
  secret's metadata records (`auto_generated`, `spec_length`,
  `spec_encoding`), under the owning tenant's context as that tenant's own
  `RotateSecret` would; the previous value stays as a retained version and the
  rollback target;
- records `rotation_reason=scheduled` and `rotation_last` on the new version;
- advances `rotation_next` by whole intervals past now, so a scan that missed
  several periods rotates once and keeps the cadence.

The write is conditional on the version the scan read
(`StoreVersionIfCurrent`): an update, a policy change or a delete that lands
between the read and the write wins, and the rotation stores nothing. A policy
enabled without a `rotation_next` (the MCP tool declares none) gets its first
deadline one interval out; an enabled policy with no deadline at all is due on
the next scan, which schedules one. An enabled policy is accepted only for a
secret that records a valid spec (FailedPrecondition otherwise): a secret
stored with an operator-chosen value has no way to make a new one. A spec
longer than 4096 (`secrets.MaxSpecLength`) is invalid for rotation, whether it
is asked for or read from stored metadata; ordinary provisioning
(`EnsureSecret`) is not bound by it. The job runs no custom rotation function:
`SetRotationPolicy` refuses a policy that names a `rotation_lambda`
(InvalidInput) rather than store one it would not perform, and a stored policy
that names one is reported as a failed rotation, with nothing written and
its deadline kept, until an operator replaces it.

It is a system job, so a cluster performs each due rotation exactly once. A
secret that cannot be read (deleted or disabled) is not rotated; a failed
rotation is counted, logged and stays due for the next scan. Every successful
scheduled rotation replaces the secret's value, so its consumers must read the
current version after a rotation. After each rotation the
secret is pruned to `rotation_retain_versions` older versions plus the current
one (nine older ones when the policy names none), so a policy that runs for
years keeps a bounded history. Independently, the Manager prunes every secret
to `secrets.versioning.max_versions` after each write (0 keeps every version).
At the Manager and the API a pruned version is not found on every backend (memory and encrypted report ErrVersionDestroyed underneath, KV ErrVersionNotFound), for a versioned read and for a rollback alike. A soft-deleted version is no rollback target, so it never counts toward the versions retention keeps. Pruning is arbitrated by the backing store: the KV backend
compare-and-deletes the exact records it scanned and deletes nothing when the
pointer's lifetime changed during the scan; the encrypted backend
compare-and-swaps the history it read, and every other history rewrite (store,
delete, rollback) is published against the bytes it read and reapplied on a
moved record, so a prune never deletes a version another node recreated, never
revives a deleted secret, and a stale writer never restores a pruned version.
A store without those verbs keeps every version (`ErrPruneUnsupported`): the
encrypted backend needs both `PutIfAbsent` and `CompareAndSwap` to prune or to
write conditionally, so pkg/kvstore.Store, which has only `CompareAndSwap`, is
refused (`ErrPruneUnsupported`, `ErrConditionalWriteUnsupported`). The
KV backend's latest-version read follows a pointer that moved while a
concurrent prune removed the version it named, so every Manager reader sees
the version that replaced it; an explicit version read is not retried: when a prune removes the requested version between the version read and the history or author read, the service reads that version again and answers not-found. The scheduler dispatches the handler only for its reserved
system job: a tenant job that names it is refused before any secret is read.

The tables live in `pkg/api/rest/routes_permissions_generated.go`,
`pkg/api/grpc/authz_mapping.go` (plus the `(qrdb.v1.permission)` annotations in
`api/proto/kms.proto`, which qrdb's unified-server interceptor enforces) and
`pkg/api/mcp/authz_qrdb.go`. The QUIC transport carries the REST routes over
HTTP/3 and the Unix socket carries gRPC, so neither has a table of its own.
None of the three is exported to the others, so each pins itself to the same
literals in its own package — `TestRoutes_SecretsVaultCarriesTenantScopedPermissions`,
`TestSecretsVaultGRPCPermissions` and `TestSecretsVaultMCPPermissions` — and the
gRPC and MCP suites additionally drive qrdb's real RBAC authorizer to prove that a tenant is admitted in its own
vault, refused when it names another tenant, and the system tenant is denied.

**The system tenant has no vault over the API.** `ScopeTenantOnly` denies it
by design, and `credentials:*` is not a fallback for system callers, because
it would give them cross-tenant reach.

## Dynamic secrets

Roles, generators and leases are described in
[dynamic-secrets.md](dynamic-secrets.md), and their API in
[api.md](api.md#dynamic-secrets).

## See also

- [engineering.md](engineering.md): configuration and invariants
- [user.md](user.md): tasks
