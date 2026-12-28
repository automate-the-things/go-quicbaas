# Identity refactor: architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The design for the SPEC row `identity-refactor`. The UI route guard is built,
> in the console's own repository. The layering is mostly future work: see
> [What the code has today](#what-the-code-has-today) and
> [The layering plan](#the-layering-plan).

## The problem

Sessions, session tokens, the TOTP second factor and the user and role
administration live in `pkg/iam`. go-qrdb already has overlapping primitives: `LoginResolver`, `Principal`, `Identity`,
`FactorStore`, `UserLookup`, the mTLS middleware and the RBAC engine. A
downstream service that wants login, sessions and RBAC must reimplement them,
although the primitives already exist one layer down.

## The layering

This is the target, not the state of the code. Each repo owns one concern and
re-exports what it builds on, so a consumer imports one SDK and gets everything
below it.

```
go-quicbaas   pkg/iam: tenants, policies, OIDC, audit, IAM admin surface
              login and session through the go-xkms SDK; the UI is an SDK consumer
     ▲ inherits
go-xkms       hardware crypto and PIV slots; auth.Factor adapters for its hardware
              re-exports go-qrdb's auth surface (Principal, Session, LoginResolver)
     ▲ inherits
go-qrdb       login resolver, factors, RBAC, session lifecycle, registration primitive
```

| Concern | Owner |
|---|---|
| `Principal`, `Identity` and `Session` types | go-qrdb |
| `FactorStore`, `UserLookup`, `LoginResolver` | go-qrdb |
| The session: issue, renewal and its tokens, for every sign-in method | go-quicbaas's OIDC provider, which go-qrdb's login ceremony asks through its `SessionIssuer` |
| Auth HTTP middleware and the RBAC engine | go-qrdb |
| The self-service registration primitive | go-qrdb |
| The sign-in routes, FIDO2 / WebAuthn and PIV / mTLS among them | go-xkms, over go-qrdb's login ceremony |
| Hardware key signing and PIV slot management | go-xkms |
| `auth.Factor` adapters that put HSM-backed keys into go-qrdb's `FactorStore` | go-xkms |
| Tenant CRUD | go-quicbaas |
| Policy, ABAC and audit | go-quicbaas |
| OIDC discovery and federation | go-quicbaas |
| The OAuth 2.0 / OIDC authorization server: authorization codes, the token endpoint's grants and mTLS client tokens (`OIDCProvider` over `TokenService`) | go-quicbaas |
| The user-management UI and the IAM admin surface | go-quicbaas |

The owners of the session and of the sign-in routes are those of the SPEC row
`unified-login`: one session authority for each node, and one route for each
sign-in method. Which row moves which concern is in the plan
([plans/1666.md](../plans/1666.md)).

Moving a concern down to go-qrdb or go-xkms removes the go-quicbaas copy once
the go-quicbaas side consumes the lower layer through `sdk/go`.

### Rules of the layering

- **An application declares its own permissions.** go-quicbaas declares the
  permissions of its domain in `pkg/permission` and registers them in go-qrdb's
  permission registry. A new go-quicbaas permission needs no go-qrdb release.
- **The cross-tenant rule belongs to go-qrdb.** Only an identity of the
  `system` tenant has cross-tenant scope. An application's role map cannot
  grant it.
- **WebAuthn credentials belong to go-xkms.** go-quicbaas stores none of its
  own. The ceremony resolves the account by email, not by user id.

### What the code has today

| Part | State |
|---|---|
| WebAuthn ceremonies and credentials | go-xkms's, through a multi-tenant adapter (`webauthn_xkms_factory.go`, `webauthn_xkms_manager.go`). See [WebAuthn / FIDO2 authentication](../iam/engineering.md#webauthn--fido2-authentication) |
| Role storage | go-qrdb's, through the adapter `qrdb_role_storage.go` |
| User storage | go-qrdb's, through `QRDBUserStorage` (`pkg/iam/qrdbadapter/user_storage.go`); `iam.User` is a projection of the go-qrdb user |
| Invitations | go-qrdb's tenant invite store, through `invite.go`; the activation claim and the PIV activator are go-quicbaas's |
| Login factors (mTLS, PIV, passkey) | go-qrdb's user auth factors. A saved passkey is also enrolled there (`webauthn_factor_writethrough.go`) |
| Login ceremony at `/api/v1/auth/login/{begin,finish}` | go-qrdb's, through `pkg/service/login_service.go`; the session it ends in is go-quicbaas's |
| Sessions, session tokens, TOTP and backup codes, the user and role administration in `IdentityStore` | go-quicbaas's own, in `pkg/iam`; no slice of the plan below has removed one |

A personal data export (`pkg/iam/gdpr.go`) does not contain the WebAuthn
credentials, because no export hook into go-xkms exists. Erasure removes them
through `WebAuthnCredentialReaper`.

## The layering plan

The first acceptance item of the row, "Layer the identity surface over
go-qrdb's overlapping primitives", is done when no concern the table above
gives to go-qrdb or go-xkms has a go-quicbaas copy left. Each copy goes in
its own slice of the row, in this order:

| Slice | The go-quicbaas copy in `pkg/iam` | Consumed instead through `sdk/go` |
|---|---|---|
| 1. Sessions | `session.go`, `session_types.go`, `session_storage.go`, `session_storage_backend.go`, `session_storage_basic.go`, `memory_session.go` | go-qrdb's `Session` and session lifecycle |
| 2. Login and tokens | The bearer and refresh minting behind `/api/v1/auth/login/{begin,finish}` and `/api/v1/iam/{refresh,validate,logout}` (`oidc_session.go`, `oidc_session_refresh.go`); `oidc_tokens.go` stays (see [What each slice keeps](#what-each-slice-keeps)) | go-qrdb's `LoginResolver`, session token minting and refresh |
| 3. Factors | `mfa.go`, `mfa_storage.go`, `mfa_storage_backend.go`, `mfa_types.go`; `cert_login_factor.go` and `piv.go` stay until slice 5 (see [What each slice keeps](#what-each-slice-keeps)) | go-qrdb's `FactorStore`, with go-xkms's `auth.Factor` adapters for hardware factors |
| 4. Users and roles | `identity.go`, `identity_role_bindings.go` except `CheckRoleBindingTenant`; `qrdb_role_storage.go` already delegates to go-qrdb's `sdk/go` and stays as that adapter (see [What each slice keeps](#what-each-slice-keeps)) | go-qrdb's `Identity`, `UserLookup` and RBAC engine |
| 5. Registration | `invite.go`, `user_invite.go`, `user_activation_claim.go`, then the PIV invite activator `piv.go` with `cert_login_factor.go` once the replacement keeps its guarantees | go-qrdb's self-service registration primitive |

Each slice holds to these rules:

- **Removal needs approval.** The files are a parallel implementation of a
  lower layer. A slice deletes a copy only once the owner has approved that
  removal.
- **The lower layer comes first.** A slice starts only when the pinned
  go-qrdb or go-xkms tag exports the primitive through its `sdk/go`. If the tag
  lacks it, the slice is a seam row in both SPECs, never a go-quicbaas
  implementation.
- **The wire contract stays.** The REST paths, the SDK verbs and their
  refusals stay the same across a slice, so the console and the SDKs need no
  change. The tests that pin them (below) pass before and after.
- **What stays in go-quicbaas** is unchanged by the plan: tenants, policy and
  ABAC, audit, OIDC discovery and federation, the OAuth 2.0 / OIDC
  authorization server, the WebAuthn multi-tenant adapter
  over go-xkms (`webauthn_xkms_factory.go`, `webauthn_xkms_manager.go`) and
  the IAM admin surface.

### What each slice keeps

A slice removes only the copy that overlaps a go-qrdb or go-xkms primitive.
Code in the same files that a retained go-quicbaas concern still calls stays,
with the tests that pin it, which pass before and after the slice.

- **Slice 2 keeps `oidc_tokens.go`.** Its `TokenService` is the token service
  of the OIDC provider (`pkg/iam/oidc.go`), which stays in go-quicbaas: OAuth
  `Authorize` mints the authorization code with `GenerateAuthCode`; the token
  endpoint's authorization-code grant redeems it with `ValidateAuthCode`;
  `TokenMTLS` issues mTLS client tokens with `IssueServiceAccountTokens`; and
  the token endpoint's grants sign with `GenerateAccessToken`,
  `GenerateIDToken` and `GenerateRefreshToken`. go-qrdb's `LoginResolver`
  and session minting replace none of these, so they stay in `oidc_tokens.go`
  as part of the OAuth 2.0 / OIDC authorization server. Slice 2 removes only
  the session minting of `oidc_session.go` and `oidc_session_refresh.go`.
  Pinned by `TestOIDCTokenAuthorizationCode`,
  `TestOIDCProvider_AuthorizationCodeGrant_RefusedWithoutRegisteredGrant`,
  `TestTokenMTLS_IssuesTheApplicationGrant`,
  `TestTokenMTLS_RefusesAnUngrantedPrincipal` and
  `TestTokenService_IssueServiceAccountTokens`.
- **Slice 3 keeps the PIV invite activator.** `PIVActivator` (`piv.go`) is
  the invite activator `pkg/service/invite_activation_service.go` calls for
  `ActivatePIV`. It runs the invite-based registration as one workflow: it
  takes the user's activation claim, redeems the invite, enrols the
  certificate as a login factor (through `cert_login_factor.go`), and marks
  the user active with `mtls` beside `piv` in the permitted methods. When
  that last step fails it undoes the factor; the invite stays spent. go-qrdb's `FactorStore` and
  go-xkms's hardware `auth.Factor` adapters cover only the enrolment step.
  So `piv.go` and `cert_login_factor.go` are not removed by slice 3: they
  move to slice 5 and are removed only when its replacement keeps every one
  of those guarantees. Pinned by `TestPIVActivator_PermitsMTLSBesidePIV`,
  `TestPIVActivator_FailedActivationPermitsNothing` (`pkg/iam`) and
  `TestPIVInvite_ActivatedCertLogsInThroughXKMS` (`pkg/server`).
- **Slice 4 keeps the role-binding tenant check.** `CheckRoleBindingTenant`
  (today in `identity_role_bindings.go`) refuses, with
  `ErrRoleBindingCrossTenant`, a role binding whose tenant is neither blank
  nor the user's own. The IAM admin surface calls it on every
  transport: REST (`pkg/api/rest/iam_user_role_bindings.go`), gRPC
  (`pkg/api/grpc/server_iam_role_bindings.go`) and MCP
  (`pkg/api/mcp/tools_iam_user_role_bindings.go`), each before it rechecks the
  caller's grant in the user's tenant.
  go-qrdb's `Identity`, `UserLookup` and RBAC engine do not scope a binding to
  the request's tenant, so the check is go-quicbaas's IAM admin surface and
  stays in `pkg/iam`: before slice 4 removes `identity_role_bindings.go`, the
  check moves to a file of its own in `pkg/iam` (`role_binding_tenant.go`),
  with the same signature and error, and the three transports keep calling it
  there, in front of the go-qrdb binding write. `qrdb_role_storage.go` is
  already the layering the slice asks for, an adapter over go-qrdb's
  `sdk/go` role client, and is not removed. Pinned through the cutover by
  `TestIAMUserRoleBindings_CrossTenantBindingRefused` (`pkg/api/rest`) and
  `TestCheckRoleBindingTenant` (`pkg/iam`).

## Authentication on UI routes

The web console lives in its own repository,
[quicbaas-console](https://github.com/automate-the-things/quicbaas-console).
In it, every route except `login`, `register` and `invite-activate` requires a valid
session. Those three are its `PUBLIC_ROUTES` set.

- **Validating the token.** On load, the console validates the stored
  `quicbaas_token` with `client.auth.authValidate`. It validates again on every
  `storage` event for that key, so a logout in one tab also signs out the other
  tabs.
- **The guard.** It waits until the validation result is known. If the session
  is unauthenticated and the route is not public, it redirects to `/login`.
  The same check decides whether the application chrome renders. There is no
  second flag that could drift from it.
- **Logout.** `client.auth.logout` revokes the session on the server. The
  console clears its local state even if that call fails.

go-quicbaas's half is the session plane the guard calls, and the SDK verbs:

- `POST /api/v1/iam/validate` and `POST /api/v1/iam/logout` are session routes
  (`pkg/api/rest/routes_iam.go`). A bearer the daemon did not mint, or no
  bearer, is answered 401 (`pkg/apimodule/module_session_verbs_e2e_test.go`);
  logout revokes the session, so the bearer no longer validates
  (`pkg/service/auth_session_test.go`).
- `authValidate` and `logout` of the TypeScript SDK's REST transport
  (`sdk/typescript/src/rest.ts`) post to those two paths.
- `/ui/*` (`pkg/api/rest/ui`) serves only the static console bundle, or the
  placeholder page when no bundle is built in. The bundle holds no data, so
  the route is public: the login page has to load before a session exists.

## What this does not do

- QuicBaaS stores no user record of its own; users are go-qrdb users.
- The UI guard is not an authorization check. Every API call is still
  authorized on the server.
