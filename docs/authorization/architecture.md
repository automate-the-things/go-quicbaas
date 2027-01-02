# Authorization — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/authorization/`.

Authorization is go-qrdb's. go-qrdb owns the policy decision point: the RBAC
authorizer, the roles and `resource:action` permissions, and the ABAC decorator
that overlays it (explicit deny overrides, explicit allow grants beyond RBAC,
no match falls through to RBAC). See
[go-qrdb auth](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/README.md#rbac-authorizer),
[ABAC decorator](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#decorator-semantics) and
[layering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/layering.md). The tenant is the subject's
OU.

This page covers only what go-quicbaas adds: where each transport hands the
request to go-qrdb, and the tenant-scoped ABAC policy store that feeds go-qrdb's
decorator.

## Where authorization is enforced

Every network transport is an authorization boundary; the in-process embedded
transport is not, because linking the SDK into a process is the grant. How each transport maps a request onto a
go-qrdb permission is in [api.md](api.md#how-each-transport-reaches-the-decision).

```
REST · QUIC · MCP ─► resource:action ─► go-qrdb authorizer (RBAC + ABAC decorator)
gRPC · Unix       ─► resource:action ─► platform-token validator (scp ceiling) ─► go-qrdb authorizer (RBAC + ABAC decorator)
```

The gRPC and Unix gate authenticates the token with the platform-token
validator and caps it by the token's scp, then asks go-qrdb's authorizer
through the embedded node (`qrdbGRPCRBACAuthorizer`,
`pkg/server/lifecycle_grpc_authz.go`); a request passes only when both allow.
For a user token the gate loads the user record and passes its stored roles
and attributes, so ABAC policies that select on user attributes apply as on
REST, and a role revoked after the token was issued no longer authorizes. A
node that is not up refuses with `QRDBNodeClientUnavailableError`; a user
record that cannot be read refuses with `GRPCUserAttributesUnavailableError`
(gRPC `Unavailable`). An unmapped method is denied.

Generating MFA backup codes, requesting a GDPR data export and creating a session belong to the tenant, and the system administrator naming another tenant is refused on every transport before any decision is rendered there (go-quicbaas#2945). On REST a user's own backup codes take `users:update` and their own export request `users:read`; another account's codes or export, and every admin-created session, keep the tenant-admin grant, `tenants:delete` in the URL tenant (go-quicbaas#3864): `tenants:create` is cross-scope in go-qrdb, so no tenant identity holds it. gRPC and MCP leave the three unmapped, so they refuse every caller.

How each is audited:

| Operation | Refused system caller in another tenant | Allowed caller |
|-----------|------------------------------------------|----------------|
| Generate backup codes | 403; no record is written in the tenant | The MFA manager writes no audit event; the response carries the new codes to the caller |
| Request a data export | 403; no export request is stored | `data_export.requested` and then `data_export.completed`, both naming the authenticated caller as actor; a `requested_by` in the body is validated and never used (`TestRequestDataExport_RequestedByIsTheCaller`) |
| Create a session | 403; no session is stored | The session manager writes no audit event |

## How go-quicbaas's own code reaches the node

Shipped today: a service takes its tenant from the request context
(`tenantctx.FromContext`, `pkg/tenantctx/tenantctx.go`) and refuses a call with
none; platform work binds the system tenant with `tenantctx.WithSystem`. On the
embedded transport a call that carries no tenant, no identity and no subject
acts for the platform: `inProcessTenant`
(`sdk/go/transport/embedded/transport.go`) binds the system tenant.

The rest of this section is the decided rule, and not all of it is shipped.
go-quicbaas's own stores already resolve through
`qrdbsdk.TenantStoreResolver`; no code binds a service principal yet (row
`service-principals`, planned).

go-qrdb checks every call on the embedded client against the identity in its
context. The node's service handles and a tenant's store check nobody: the
embedding program is their admission control
([go-qrdb embedding](https://github.com/automate-the-things/go-qrdb/blob/main/docs/embedding.md#trust-model)). Which of
them a piece of go-quicbaas uses follows from whose data it touches:

| Data | Path | Who decides |
|---|---|---|
| A go-qrdb service go-quicbaas re-exports: users, roles, tenants, key-value, time series, vectors, indexes | The embedded client, with the caller's own identity in the context | go-qrdb, by its own permission for the operation. The go-quicbaas verb asks for the same permission, so one grant opens both |
| A record of go-quicbaas's own in a tenant: an entity store, and a secret until row `secrets` hands it to go-qrdb's credential store | The tenant's own store, from go-qrdb's `TenantStoreResolver` (go-qrdb `tenant-dao-opener` once it is pinned) | go-qrdb's authorizer, by the verb's go-quicbaas permission, at the transport's gate and before the store is opened |
| The node's own work with no caller behind it: start-up loads, sweeps, readiness | The embedded client as the service principal, which the task itself binds | The service principal's grant |

- The service principal never stands in for a caller. A call that has a caller
  runs as that caller or, for an own record, after that caller's check.
- An own store takes its tenant from the call as it was authorized, never from
  a request field. A call with no identity or no tenant is refused before a
  store is opened.
- That rule has no exception on the embedded client, and none for secrets. A
  call there with no identity, with no tenant, or with only the system tenant
  bound is refused for a secret as it is for a parameter; no missing identity
  is read as the platform. That the embedded transport is
  no authorization boundary means that the embedding program chooses the
  identity it binds, never that a call without one is the platform's own.
  Start-up code, a test and an embedding application bind the service
  principal, or an identity of their own, before the call.
- No user or role is given a go-qrdb data permission so that a go-quicbaas verb
  works: `kv:get` would read every record of the tenant past the service that
  guards it.
- A tenant delegation is not used for a caller's request. It is the way a
  service acts in a tenant by itself.
- Each own store has a test on all six transports with three callers: one
  without the verb's permission, one of another tenant, and one with no
  identity. Each is refused, and nothing is read or written.

## The ABAC policy store

go-qrdb evaluates ABAC policies but does not store them per tenant. go-quicbaas
keeps them and pushes the full set into go-qrdb's live decorator:

| Piece | Source | Role |
|---|---|---|
| `iam.PolicyEngine` | `pkg/iam/policy.go` | policy CRUD, validation, test, simulate, effective permissions |
| `iam.PolicyStorage` | `pkg/iam/storage.go`, `BackendStorage` in `storage_backend.go` | policies persisted per tenant in the IAM store |
| `qrdbABACSync` | `pkg/server/abac_sync.go` | after every create, update and delete, once at startup, and each time a tenant's barrier opens, reloads go-qrdb's decorator with every tenant's policies plus the system tenant's |
| `policyToABAC` | `pkg/server/abac_sync.go` | field-for-field copy of `iam.Policy` onto go-qrdb's ABAC policy |
| `qrdbPolicySimulator` | `pkg/server/abac_simulator.go` | evaluates one draft policy in a scratch decorator; nothing is stored |
| `qrdbPEPRBACAuthorizer` | `pkg/server/pep_rbac_authorizer.go` | `PolicyEngine.Evaluate` and `TestPolicy` ask the embedded node's authorizer, and name the policy and rule that allowed a request |

`server.initializeIAMComponents` (`pkg/server/iam_init.go`) wires the engine
and runs the initial `SyncABAC` after unseal, before the first request; if that
sync fails, the server logs a WARN and starts. A tenant whose barrier is sealed
stands in the live set as one deny policy (`tenant-sealed`): every request in it
is denied except those on `tenant_barrier`, until the tenant is unsealed. A
reload go-qrdb rejects leaves the previous policy set in force
([live reload](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#live-reload)).

The policy document is go-qrdb's schema
([policy schema](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#policy-schema)).
`iam.Policy.Validate` adds go-quicbaas's own checks: `apiVersion`,
`metadata.name` and `metadata.tenant` are required, `kind` must be `Policy`,
and there must be at least one rule. A create or update also compiles the new
policy alone before it is stored (`qrdbABACSync.CheckPolicy`), so a policy
with a condition that does not parse is refused as invalid input. When a
policy already in the store prevents the reload, the write fails with an
internal error (`ABACReloadError`), and only the server log names that policy.

### What reaches the decision

For a policy-engine check (PEP check, policy test), `subjectToQRDBIdentity` passes go-qrdb the subject ID, the tenant, the roles
and the string-valued subject attributes. No request context (IP, time,
protocol, resource attributes) is passed, so policy conditions on request
context have nothing to match.

## What the service principal will hold

Not shipped: go-quicbaas has no service principal and no grant list in this
release. Row `service-principals` (planned) gives its own service a principal
record and a role, created from the signed release's declaration. The role
holds exactly the permissions its named platform tasks use. A permission no
platform task uses is removed; one that only a caller's request uses is never
added, because that request runs as its caller.

## A system administrator and another tenant's record

On the IAM administration operations a system-tenant caller that names a tenant
acts in that tenant (`tenantctx.AdminTarget`). The operation's own permission
still applies: over REST `tenants:read` to read a tenant record,
`tenants:create` to update it and `tenants:delete` to delete it. On operations
that read or write the tenant's own data the same caller is refused with
`CrossTenantError` (`tenantctx.DataTarget`). Every other caller names only its
own tenant.

Row `system-administrator-tenant-writes` (planned) moves suspending, resuming
and deleting a tenant to the system tenant's service principal, on request.

## Agent access control

Disabling and enabling a fleet node is the agent-fleet feature; see
[agent-fleet API](../agent-fleet/api.md).

## See also

- [API](api.md) · [CLI](cli.md) · [engineering](engineering.md) · [user guide](user.md)
- [IAM policy API](../iam/api.md#policy-api) — the policy and PEP routes
