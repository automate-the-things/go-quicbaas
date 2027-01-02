# Authorization — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/authorization/`.

Authorization is go-qrdb's. go-qrdb owns the policy decision point, the
`resource:action` vocabulary, the built-in roles and the ABAC overlay; see
[go-qrdb auth](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/README.md),
[roles](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/roles.md) and
[ABAC](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md).
The tenant is the subject's OU. This page covers only what go-quicbaas adds:
how each transport maps a request onto a go-qrdb permission, the roles surface,
policy validation, and the permissions go-quicbaas contributes to go-qrdb's
registry.

## How each transport reaches the decision

| Transport | Mapping | Decision |
|---|---|---|
| REST | `frozenRoutePermissions` (`pkg/api/rest/routes_permissions_generated.go`) gives every route its `RouteAuth` class and `resource:action`; `applyFrozenPermissions` (`pkg/api/rest/routes.go`) applies it, and `pkg/apimodule` registers each route with go-qrdb's API server (`RegisterHTTP`) | go-qrdb's authorizer |
| QUIC | the REST route table carried over HTTP/3; see [multiprotocol-api](../multiprotocol-api/architecture.md#authentication--authorization) | as REST |
| gRPC | go-qrdb RPCs carry their permission in go-qrdb's `permission` method option (`qrdbv1.E_Permission`), read by `methodPermission` (`pkg/apimodule/module_grants.go`); go-quicbaas RPCs map through `grpcMethodPermissions` (`pkg/api/grpc/authz_mapping.go`) | `authorizeGRPCRequest` (`pkg/api/grpc/authz_interceptor.go`) checks the token's scp, then go-qrdb's authorizer decides |
| Unix | the Unix socket serves the same gRPC server | as gRPC |
| MCP | tool name → `resource:action` through `qrdbToolExactMapping`, then the longest match in `qrdbToolPrefixMapping` (`pkg/api/mcp/authz_qrdb.go`); OAuth 2.1 bearer and audience rules in [mcp-server/api.md](../mcp-server/api.md#authorization) | go-qrdb's authorizer |
| Embedded | none: linking the SDK into a process is the grant | — |

A REST route with no entry in `frozenRoutePermissions` makes
`applyFrozenPermissions` panic, so a new route cannot ship unmapped. A gRPC
method with no mapping is refused with `PermissionDenied`
(`UnmappedMethodError`). The REST table is hand-maintained;
`TestRoutes_FrozenPermissionsGolden` (`pkg/api/rest/routes_test.go`) diffs it
against `pkg/api/rest/testdata/route_permissions.golden` and
`route_surface.golden` (tag-gated routes go in the `_<tag>.golden` fragments,
such as `route_permissions_rag.golden`).

Routes classed `RouteAuthPublic` carry their own credential or none: health
and version, the `/.well-known/` discovery documents and JWKS, ACME, the OCI
registry under `/v2`, OAuth2 authorize, token, token-mtls, revoke, introspect
and userinfo, reading, updating and deleting a client registration
(`/oauth2/register/{client_id}`), the SDLC webhook
(`/api/v1/sdlc/webhook/{projectID}`), login (`/api/v1/auth/login/*`,
`/api/v1/auth/register/*`, PIV login, provider login and callback), token
refresh, WebAuthn login (`/api/v1/iam/{tenant_id}/webauthn/login/*`), fleet
enrollment, invite lookup and activation, and the `/docs` and `/ui` pages.

The REST and MCP tables name a permission in two ways: some entries take a
`Permission*` constant of go-qrdb or a constant of `pkg/permission`, through
`permEntry` (REST) and `toolPerm` (MCP); the others write the resource and the
action as string literals.

## Roles: `quicbaas.RBAC` — SDK package `sdk/go/client/rbac`

Roles only; users are go-qrdb's and are administered over the IAM surface
([../iam/api.md](../iam/api.md)). Role records are go-qrdb's, reached through
`QRDBRoleStorage` (`pkg/iam/qrdb_role_storage.go`) over go-qrdb's `RoleClient`.

| SDK method | REST / QUIC | gRPC / Unix | MCP tool | Embedded | Permission (REST) | Permission (gRPC, MCP) |
|---|---|---|---|---|---|---|
| `CreateRole` | `POST /api/v1/tenants/{tenant_id}/roles/` | `QuicBaaS.CreateRole` | `qrdb_role_create` | yes | `roles:create` | `roles:create` |
| `ListRoles` | `GET /api/v1/tenants/{tenant_id}/roles/` | `QuicBaaS.ListRoles` | `qrdb_role_list` | yes | `roles:list` | `roles:list` |
| `DeleteRole` | `DELETE /api/v1/tenants/{tenant_id}/roles/{role_id}` | `QuicBaaS.DeleteRole` | `qrdb_role_delete` | yes | `roles:delete` | `roles:delete` |
| `AssignRole` | `POST /api/v1/tenants/{tenant_id}/users/{user_id}/roles` | `QuicBaaS.AssignRole` | `qrdb_role_assign` | yes | `roles:assign` | `roles:assign` |
| `RevokeRole` | `DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/roles/{role}` | `QuicBaaS.RevokeRole` | `quicbaas_role_revoke` | yes | `roles:unassign` | `roles:unassign` |

The gRPC service is `quicbaas.v1.QuicBaaS`. The server serves the MCP tools,
and the SDK's MCP transport maps each verb to its tool, so the call reaches the
server. The transport does not decode the answer, so the client returns the
error "invalid response type" and these methods do not work over MCP
(`MISSING`). The server also serves
`GET` and `PUT /api/v1/tenants/{tenant_id}/roles/{role_id}` and
`POST /api/v1/tenants/{tenant_id}/roles/reconcile`, which this SDK package does
not wrap. The CLI's role verbs go through the IAM client
(`Identity().IAM()`), not this package ([cli.md](cli.md)). On gRPC the role
RPCs of `quicbaas.iam.v1.IAMService` (`CreateRole`, `GetRole`, `UpdateRole`,
`DeleteRole`, `ListRoles`, `AssignRole`, `RevokeRole`) have no mapping and are
refused; `ReconcileRoles` takes `roles:create`.

Over REST every verb is tenant-scoped. The tenant comes from the request
context (`transport.ContextWithTenant`), then from `rest.WithDefaultTenant`;
with neither, the call fails with `INVALID_INPUT` before anything is sent.
`CreateRole` sends the role name as the role ID, so the other verbs address a
role by its name. The server keys users by a numeric ID, so `Username` must be
that ID; any other value fails with `INVALID_INPUT`.

## Validating a policy

`Identity().IAM().Policy().Validate(ctx, tenantID, policy)` checks an ABAC
policy document ([engineering](engineering.md)) without storing it. It sends
`policy.Name` as the request name; the server compares it with the document's
`metadata.name`. An empty name is not checked, and the SDK omits it rather
than sending an empty value.

| Transport | Request | Name | Permission |
|---|---|---|---|
| REST / QUIC | `POST /api/v1/tenants/{tenant_id}/policies/validate` | `?name=` query parameter | `iam_policies:test` |
| gRPC / Unix | `IAMService.ValidatePolicy` | `ValidatePolicyRequest.name` (field 3) | `iam_policies:test` |
| MCP | `quicbaas_iam_policy_validate` | top-level `name` argument | `iam_policies:test` |
| Embedded | `quicbaas.IAM.Policy/Validate`; `spec_yaml` is required | `Name` | none |

A mismatch is a validation result, not a transport error: the response is
`valid: false` with the `PolicyNameMismatchError` text (`pkg/iam/policy_name.go`),
`policy metadata.name "p1" does not match the request name "p2"`.

## Permissions go-quicbaas contributes to go-qrdb

go-qrdb does not know the broker's domain verbs. `pkg/permission` holds the one
list of go-quicbaas's contributions (`contributions`): each entry names the
permission, its scope (`qrdbsdk.RegisterPermissionScope`), the built-in roles
that hold it (`qrdbsdk.RegisterPermissionRoleGrant`; the `agent:runtime`
permissions are in no built-in role) and its FIPS 140-3
AS10.03 duty (`qrdbsdk.RegisterPermissionDuty`). `server.NewServer`, the sole
composition root, calls `permission.Register()` before any component starts.
A permission missing from the registry cannot be held by any role: go-qrdb's
role store rejects it, and an endpoint mapped onto it is always denied.

The source is authoritative for scopes, roles and duties:

| Family | Permissions |
|---|---|
| `attestation` | `verify`, `attest`, `provision` |
| `audit_events` | `record`, `delete` |
| `sdlc` | `read`, `bind`, `unbind`, `issue_create` |
| `agents` | `read`, `write` |
| `agent:runtime` | `spawn`, `prompt`, `status`, `infer` |
| `policy_documents` | `read`, `write` |
| `prompts` | `read`, `write`, `history` ([prompt-sets](../software-factory/engineering.md#permissions)) |
| `cost_settings` | `write` |
| `worker_images` | `read`, `refresh` |
| `agent_accounts` | `read`, `list`, `write`, `rotate`, `delete`, `materialize` |
| `spend_policy` / `spend_report` | `write` / `read` |
| `placement` | `read`, `place`, `manage`, `consent` |
| `service_registry` | `register`, `read` |
| `services` | `deploy`, `control` |
| `federation_linking` | `manage` |
| `shared_state` | `manage` |

Role grantability, scope and the Security Officer's separated duties are
go-qrdb's rules; see
[roles](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/roles.md#separation-of-duties).

Guard tests make an unregistered mapping a test failure:

| Transport | Test |
|---|---|
| REST | `TestRESTPermissions_EveryMappingIsRegistered` (`pkg/api/rest/authz_permission_registration_test.go`) |
| gRPC | `TestGRPCPermissions_EveryMappingIsRegistered` (`pkg/api/grpc/authz_permission_registration_test.go`) |
| MCP | `TestMCPPermissions_EveryMappingIsRegistered` (`pkg/api/mcp/authz_qrdb_coverage_test.go`) |

`TestNewServer_RegistersQuicBaaSPermissions` (`pkg/server`) proves production
registers them too; the `TestRegister_*` and `TestContributions_*` tests in
`pkg/permission` read each grant and duty back from go-qrdb's live registry.

## See also

- [CLI](cli.md) · [architecture](architecture.md) · [engineering](engineering.md) · [user guide](user.md)
- [MCP authorization](../mcp-server/api.md#authorization) — OAuth 2.1 for MCP
