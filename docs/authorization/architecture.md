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

Generating MFA backup codes, requesting a GDPR data export and creating a session belong to the tenant, and the system administrator naming another tenant is refused on every transport before any decision is rendered there (go-quicbaas#2945). On REST a user's own backup codes take `users:update` and their own export request `users:read`; another account's codes or export, and every admin-created session, keep the tenant-admin grant, `tenants:delete` in the URL tenant (owner ruling 361c, go-quicbaas#3864): `tenants:create` is cross-scope in go-qrdb, so no tenant identity holds it. gRPC and MCP leave the three unmapped, so they refuse every caller.

How each is audited:

| Operation | Refused system caller in another tenant | Allowed caller |
|-----------|------------------------------------------|----------------|
| Generate backup codes | 403; no record is written in the tenant | The MFA manager writes no audit event; the response carries the new codes to the caller |
| Request a data export | 403; no export request is stored | `data_export.requested` and then `data_export.completed`, both naming the authenticated caller as actor; a `requested_by` in the body is validated and never used (`TestRequestDataExport_RequestedByIsTheCaller`) |
| Create a session | 403; no session is stored | The session manager writes no audit event |

## The ABAC policy store

go-qrdb evaluates ABAC policies but does not store them per tenant. go-quicbaas
keeps them and pushes the full set into go-qrdb's live decorator:

| Piece | Source | Role |
|---|---|---|
| `iam.PolicyEngine` | `pkg/iam/policy.go` | policy CRUD, validation, test, simulate, effective permissions |
| `iam.PolicyStorage` | `pkg/iam/storage.go`, `BackendStorage` in `storage_backend.go` | policies persisted per tenant in the IAM store |
| `qrdbABACSync` | `pkg/server/abac_sync.go` | after every create, update and delete, and once at startup, reloads go-qrdb's decorator with every tenant's policies plus the system tenant's |
| `policyToABAC` | `pkg/server/abac_sync.go` | field-for-field copy of `iam.Policy` onto go-qrdb's ABAC policy |
| `qrdbPolicySimulator` | `pkg/server/abac_simulator.go` | evaluates one draft policy in a scratch decorator; nothing is stored |
| `qrdbPEPRBACAuthorizer` | `pkg/server/pep_rbac_authorizer.go` | `PolicyEngine.Evaluate` and `TestPolicy` ask the embedded node's authorizer, and name the policy and rule that allowed a request |

`server.initializeIAMComponents` (`pkg/server/iam_init.go`) wires the engine
and runs the initial `SyncABAC` after unseal, before the first request. A
reload go-qrdb rejects leaves the previous policy set in force
([live reload](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#live-reload)).

The policy document is go-qrdb's schema
([policy schema](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md#policy-schema)).
`iam.Policy.Validate` adds go-quicbaas's own checks: `apiVersion`,
`metadata.name` and `metadata.tenant` are required, `kind` must be `Policy`,
and there must be at least one rule.

### What reaches the decision

For a policy-engine check (PEP check, policy test), `subjectToQRDBIdentity` passes go-qrdb the subject ID, the tenant, the roles
and the string-valued subject attributes. No request context (IP, time,
protocol, resource attributes) is passed, so policy conditions on request
context have nothing to match.

## Agent access control

Disabling and enabling a fleet node is the agent-fleet feature; see
[agent-fleet API](../agent-fleet/api.md).

## See also

- [API](api.md) · [CLI](cli.md) · [engineering](engineering.md) · [user guide](user.md)
- [IAM policy API](../iam/api.md#policy-api) — the policy and PEP routes
