# Multi-Tenancy — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/multi-tenancy/`.

QuicBaaS provides data isolation across all services via tenant-scoped storage keys and per-tenant barriers.
Every operation is scoped to the tenant bound in the request context. A tenant has one of four isolation types: `prefix`,
`barrier`, `volume` or `raft`.

## Architecture

```
Client Request
    │
    ▼
API Layer (REST/gRPC/MCP/Unix)
    │  binds the authenticated caller's tenant under go-qrdb's central key
    ▼
Service Layer (pkg/service/)
    │  tenantctx.FromContext / prepareTenantContext(ctx) → refuses an
    │  unbound context, validates the tenant ID
    │  adds the tenant to the storage key
    ▼
go-qrdb storage
       its barrier encrypts and decrypts
```

Every service follows the same pattern:

1. Read the tenant from go-qrdb's central context key through
   `pkg/tenantctx` (see "Request Tenant Resolution" below) — the one helper
   every service uses; there is no go-quicbaas-private tenant key
2. Validate tenant ID (alphanumeric, hyphens, underscores; max 128 chars)
3. Scope the storage key to the tenant (see [Service coverage](#service-coverage))
4. Perform storage operation with scoped key
5. Strip tenant prefix from response keys

## Tenant ID Rules

| Rule | Value |
|------|-------|
| Max length | 128 characters |
| Allowed chars | `[a-zA-Z0-9_-]` |
| Empty value | Refused — an absent tenant is never the system tenant (see below) |
| Path separators | Rejected |

Validation is shared across all services via `validateTenantID()` and `isValidTenantChar()` in `pkg/service/kms_tenant.go`.

## Request Tenant Resolution

`pkg/tenantctx` is the single read and bind point for the
tenant a request acts for. It owns no context key: the tenant lives under
go-qrdb's central key (`qrdbsdk.ContextWithTenant` / `TenantFromContext`),
which go-qrdb's `AuthMiddleware` binds from the authenticated identity.
QuicBaaS's own authenticating paths bind it through `tenantctx.WithTenant`.

| Function | Use |
|----------|-----|
| `FromContext(ctx, op)` | The bound tenant, or a `*MissingTenantError` (coded `ErrForbidden`, so 403 / `PermissionDenied` on every transport). Every service that scopes records reads this. |
| `Target(ctx, op, requested)` | Resolve a caller-supplied tenant (a `tenant_id` field, an `X-Tenant-ID` header). Empty means the caller's own tenant; the caller's own tenant is accepted; anything else is a `*CrossTenantError` (coded `ErrForbidden`) for **every** caller, the system tenant included — a request field is not an authorization. |
| `AdminTarget(ctx, op, requested)` | As `Target`, except that a system-tenant caller that names a tenant acts in that tenant. Used by the tenant administration verbs and by REST paths that name a tenant. |
| `DataTarget(ctx, op, requested)` | The tenant whose own data a read may return: a system caller that names another tenant is refused. |
| `WithTenant` / `WithSystem` | Bind a tenant. In-process callers that act for the platform bind the system tenant explicitly: the embedded transport does so at `Request`/`RequestStream` when the caller bound none, and `auth.NewSystemContext` does so for daemon-internal jobs. |
| `Lookup(ctx)` | The login and token plane only, which runs before a tenant is known; never for scoping records. |

**Fail closed.** A context with no tenant bound is refused. Inside the
services the system tenant maps to the empty, unprefixed platform scope
(`prepareTenantContext` returns `""` for it), and that scope is reached only by
binding the system tenant.

**Platform tokens carry a tenant.** go-qrdb folds an identity with an empty
tenant onto the system tenant, so a validated platform token whose
`tenant_id` is empty is refused before that can happen: on REST by
`Server.AuthenticateHTTP` (`EmptyTenantTokenError`), and on gRPC, MCP, QUIC
and Unix by the platform-bearer authenticator registered with
`qrdbnode.WithAuthenticators` (`PlatformBearerTenantRequiredError`).

## The System Tenant

The empty tenant ID and the literal `"system"` (`iam.SystemTenantID` /
`qrdbsdk.SystemTenantID`, an alias of qrdb's `tenant.SystemTenantID`) denote
the **same** structurally privileged scope: the platform / control plane, not
a tenant namespace named "system". `qrdbsdk.IsSystemTenant(tenantID)`
is the one predicate for this question. A storage scope carrying either value is
exempt from per-tenant key scoping; an authenticated caller is a different
question (see below). An ordinary tenant ID
(including one that merely resembles "system", e.g. `"System"` or
`"system-2"`) is still fully isolated.

### An empty caller tenant is not the system tenant

`IsSystemTenant("")` is true because an unbound *storage* scope resolves to
the system namespace. That does not make an *authenticated caller* with an
empty tenant the system tenant. Only a principal whose tenant is the system
tenant id itself acts as system; `auth.IsSystemSubject(subject)` is the
predicate for that question. An authenticated principal with an empty tenant
is bound to no tenant and is refused:

| Site | Empty-tenant caller gets |
|------|--------------------------|
| Per-tenant barrier read and mutate gates (`pkg/service`) | `ErrForbidden` |
| Embedded IAM admin and account-reservation scoping | `PermissionDeniedError` |
| REST `requireTenantSubject` | `400 tenant ID is required`; it refuses the system tenant in the same way |

On the embedded transport, an **unbound** context (the host process, no
subject at all) is the grant and keeps its access.

### Asking the question from outside quicbaas

The SDK re-exports the same symbols from `sdk/go`, so an embedding host need
not import go-qrdb:

| SDK symbol | Meaning |
|------------|---------|
| `quicbaas.SystemTenantID` | The reserved system tenant id |
| `quicbaas.IsSystemTenant(tenantID string) bool` | The canonical predicate — true for the system id **and** the empty string |
| `quicbaas.AuthIdentity` | The authenticated principal carried on a request context |
| `quicbaas.IdentityIsSystemTenant(*AuthIdentity) bool` | Same question for an identity; a nil identity is system-scoped (internal boot pipeline) |

These are aliases of the engine's own symbols. Use the predicates rather than comparing
against `SystemTenantID`: a bare string comparison misses the empty-tenant
case and silently under-privileges internal callers.

`AuthIdentity` is named apart from the SDK's existing `Identity` — that one is
the entity resolved by a login ceremony's `FinishLoginResponse`, a different
type.

## Service Coverage

| Service | Tenant helper file in `pkg/service` | How records are scoped |
|---------|-------------------|----------------|
| KMS | `kms_tenant.go` | Key IDs under `tenant/{tenantID}/` |
| Secrets | `secrets_tenant.go` | Paths under `tenant/{tenantID}/` |
| Time series | `timeseries_tenant.go` | Metric names under `ts-tenant/{tenantID}/` |
| Parameter store | `parameter_tenant.go` | Paths under `tenant/{tenantID}/` |
| Vector | `vector_tenant.go` | Namespaces under `tenant/{tenantID}/` |
| Scheduler | `scheduler_tenant.go` | One job store namespace per tenant |
| Dynamic secrets | — | The caller's tenant is bound (`bindCallerTenant`) and selects the store |
| Certificate | `certificate_tenant.go` | Each certificate is bound to the tenant it was issued for, and that tenant is checked |
| Embedding | `embedding_tenant.go` | The context's tenant is validated; the cache is not separated by tenant |
| Object storage | `objectstorage_tenant.go` | Catalog keys under `tenant/{tenantID}/`; `objectStorageTenant` (`tenantctx.Target`) resolves the tenant |
| Account, agent catalog, cost settings, spend policy | `tenant_target.go` | `targetTenantContext` (`tenantctx.Target`) |
| IAM | — | The transports check the tenant a request names (below) |

### Caller-Named Tenants

A tenant named in a request is never an authorization by itself.

**Services.** A `tenant_id` field or an `X-Tenant-ID` header goes through
`tenantctx.Target`, so it may only repeat the caller's own tenant, the system
tenant included. An embedded SDK caller names its tenant with
`transport.ContextWithTenant`. One that names none is bound as the system
tenant and is refused on the account, agent catalog, cost and spend APIs for
any other tenant.

**gRPC.** The IAM (users, roles, policies, apps, consent, impersonation,
WebAuthn credentials), MFA, federation, project and session servers check
`tenant_id` with `requireCallerTenant` before the service is reached. So do
`SubscribeSessionEvents` and `GetSessionConversation`; an omitted `tenant_id`
on the latter reads the caller's own conversation. `PushEvents`, the fleet
daemon's ingest stream for many tenants, is not checked this way.

**REST.** Handlers that take the tenant from the path resolve it in
`pkg/api/rest/tenant_target.go`:

| Helper | Tenant caller | System caller that names another tenant |
|--------|---------------|------------------------------------------|
| `Server.urlTenant` (apps, federation providers, policies, roles) | Its own tenant only; otherwise `403` | Acts in that tenant, after `authorizeTenantLift` has checked the route's permission there |
| `Server.urlTenantData` (users and their profile, roles, GDPR, MFA, sessions, WebAuthn credentials and federation links) | Its own tenant only; otherwise `403` | `GET` and `HEAD` are refused with `403`; writes behave as `urlTenant` |
| `Server.urlTenantDataOut` (generate MFA backup codes, request a data export, create a session for a user) | Its own tenant only; otherwise `403` | Refused with `403` |

`authorizeTenantLift` fails closed: `403` when the route carries no permission,
`503` when no authorizer is configured, `401` without an identity.

**Tenant administration.** Reading, updating and deleting a tenant resolve it
with `tenantctx.AdminTarget` on REST, gRPC and MCP: a tenant caller reaches only
its own tenant, a system caller any tenant. The verbs that change a tenant
barrier are the exception: they refuse the system tenant.

**Outside the check** are the flows that run before authentication: federated
login begin and callback, invite activation and self-registration.

### Objects Found by Id

Checking the tenant a request names is not enough when the handler then
looks the object up by its id alone. The verbs below look the object up
inside the resolved tenant. An object owned by another tenant answers the
same not-found as a missing id, so a caller cannot use the response to probe
for ids that exist elsewhere.

| Verbs | Lookup | Transports |
|-------|--------|------------|
| App get, update, delete, rotate secret | `AppManager.*InTenant` (`pkg/iam/oidc_app.go`) | REST, gRPC, service layer, embedded |
| MFA enrollment complete and cancel, challenge verify | `MFAManager` takes the user and tenant (`pkg/iam/mfa.go`) | REST, gRPC, MCP; embedded (enrollment complete only) |

REST binds an MFA record to both the URL's user and its tenant. The gRPC,
MCP and embedded requests carry no user id, so those transports bind the caller's
tenant only. The service layer's app verbs take the tenant from
`tenantctx.Target`, and a context with no tenant is refused.

The MFA manager refuses an empty tenant. Cancelling an unknown enrollment id
answers not-found instead of succeeding silently.

Verbs whose request carries a `tenant_id` honour it only when it names the
caller's own tenant, through `tenantctx.Target`. Naming another tenant is
refused before the manager is reached, and the system tenant gets no lift.

| Verbs | Check | Transports |
|-------|-------|------------|
| App register and list | `tenantctx.Target` | service layer (MCP, QUIC), embedded |
| App get, update, delete, rotate secret | `tenantctx.Target`, then the `InTenant` lookup | embedded |
| MFA begin enrollment, status, disable, backup codes | `tenantctx.Target` (MCP `mfaTenant`), `requireCallerTenant` (gRPC) | MCP, gRPC, embedded |
| MFA begin challenge | The same | MCP, gRPC |

gRPC `VerifyCode` takes the same check. The embedded transport resolves the
tenant from the call's binding (`inProcessTenant`): a host that names a
tenant with `transport.ContextWithTenant` acts in that tenant only.

## Isolation Patterns by Service

### Full Key Scoping (KMS, Secrets, Parameter Store, Vector, TimeSeries)

These services store data in QuicBaaS's KVStore. All storage keys are prefixed with the tenant namespace:

```
# KMS key of the system tenant
my-key

# KMS key of tenant acme-corp
tenant/acme-corp/my-key
```

List operations return only the requesting tenant's data with prefixes stripped from the response.

### Scheduler

Each tenant has its own job store namespace. The service resolves the tenant
with `tenantctx.Target`, so a job's target tenant may only be the caller's own,
and a list returns only that tenant's jobs.

## Error Handling

| Error Code | Scenario |
|------------|----------|
| `ErrInvalidInput` | Tenant ID fails validation |
| `ErrForbidden` | No tenant is bound (`*MissingTenantError`), or the request names another tenant (`*CrossTenantError`) |
| `ErrCrossTenantAccess` | A record belongs to another tenant |

`CrossTenantError` carries `Operation`, `CallerTenant` and `TargetTenant`.

## Barrier Encryption

Services do not encrypt records for isolation; they only scope keys. go-qrdb's
barrier encrypts what is stored.

## Testing

The tenant tests of the services are in `pkg/service/*_tenant*_test.go`, those
of the context helpers in `pkg/tenantctx`:

```bash
make test-unit GO_TEST_PKGS="./pkg/service/... ./pkg/tenantctx/..."
```

## Tenant Isolation Modes

The modes are described in
[architecture.md](architecture.md#tenant-isolation-modes). The isolation type is
part of the create request:

```go
tenant, err := tenants.CreateTenant(ctx, iam.CreateTenantOptions{
    ID:            "acme-corp",
    Name:          "Acme Corp",
    IsolationType: qrdbsdk.TenantIsolationType("prefix"),
})
```

## Tenant Entitlements and Quotas

The entitlement fields are listed in
[architecture.md](architecture.md#tenant-entitlements). The engine quota fields
are:

- `max_databases`, `max_raft_groups`, `max_replicas_per_group`, `max_total_replicas`
- `max_collections`, `max_keys`, `max_storage_bytes`, `max_database_size_bytes`
- `max_users`, `max_roles`, `max_certificates`, `max_backups`
- `max_vector_dims`, `max_ts_metrics`, `max_dedicated_wal_groups`
- `system_barrier_quota`

Both are set when the tenant is created (`engine_quotas` and
`engine_entitlements`) and changed with:

- REST: `PATCH /api/v1/tenants/{tenant_id}/quotas` and `/entitlements`, which
  answer `204`
- gRPC: `TenantBarrier.UpdateQuotas` and `UpdateEntitlements`
- MCP: `qrdb_tenant_update_quotas` and `qrdb_tenant_update_entitlements`

### The user limit of a tenant

`TenantSettings.MaxUsers` (`max_users`) is a second limit, separate from the
engine quota `Quotas.MaxUsers`. QuicBaaS IAM enforces it in
`DefaultTenantManager.CheckQuota`, which counts the tenant's users in the user
store. No usage counter is kept.

- Every path that creates a user through `pkg/iam` checks it: a create, an
  invite, a batch import, self-registration, a first federated sign-in, and
  the record of a fleet node or workload principal. A create over the limit
  gets the same resource-exhausted error as the policy and app quotas.
- Every user record counts, whatever its lifecycle state.
- Zero means no limit.
- A limit below the present count refuses new users and removes none.
- The check and the write are one step within a server process. Two server
  processes that create users in one tenant at the same moment can each take
  the last place: the engine has no create that is conditional on the count.
- A user created through the engine's own user service, not through
  `pkg/iam`, is held only to the engine quota.

## Tenant Enable-Encryption

A barrier in the `none` state is migrated to an encrypted one with the calls
below. `passphrase` is base64 on every route.

```bash
# System scope: enable shared cluster barrier
curl -X POST https://quicbaas.example.com:8443/api/v1/barrier/enable-encryption \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{
    "target_strategy": "shamir",
    "passphrase": "bXktd3JhcHBpbmctcGFzc3BocmFzZQ==",
    "shamir_threshold": 2,
    "shamir_total": 3
  }'

# Tenant scope: enable per-tenant barrier
curl -X POST https://quicbaas.example.com:8443/api/v1/tenants/acme-corp/barrier/enable-encryption \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{
    "target_strategy": "passphrase",
    "passphrase": "dGVuYW50LXdyYXBwaW5nLXBhc3NwaHJhc2U="
  }'

# Tenant scope on the go-qrdb wire mount — what go-qrdb's SDK and
# `quicbaas barrier enable-encryption --tenant acme-corp` send
curl -X POST https://quicbaas.example.com:8443/v1/barrier/enable-encryption \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{
    "strategy": "passphrase",
    "tenant_id": "acme-corp",
    "passphrase": "dGVuYW50LXdyYXBwaW5nLXBhc3NwaHJhc2U="
  }'
# => 200 {"status":"migration_started","scope":"tenant"}
```

The `/api/v1` routes take `target_strategy`, derive the scope from the path
and answer `204`; the system route rejects a body `tenant_id` with `400`
rather than migrate the system barrier in its place. The `/v1/barrier/enable-encryption` mount speaks go-qrdb's
wire format: `strategy`, a body `tenant_id` selecting the
tenant barrier (empty = system), and `200 {status, scope}`. It authorizes the
scope it was given: `tenant_barrier:enable_encryption` against the named
tenant, or `seal:enable_encryption` against the system tenant when `tenant_id`
is empty. A tenant admin can therefore migrate its own barrier on this mount,
but not the system barrier or another tenant's. On every route the service
binds a tenant-scoped migration to the caller's own tenant.

The tenant must have a barrier of its own, and its `allowed_barrier_modes` must
allow the target strategy; see
[architecture.md](architecture.md#tenant-entitlements). The endpoint is
documented in the [Barrier API](../barrier/api.md).

## KMS key names

The key service names a key of the system tenant `{keyID}` and a key of any other
tenant `tenant/{tenantID}/{keyID}`. Generate, import,
get, list, rotate and delete all act on the caller's tenant: another tenant's
key is not found, and a list returns only the caller's keys. The service is
described in [../kms/architecture.md](../kms/architecture.md).
