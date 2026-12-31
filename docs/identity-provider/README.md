# Identity provider contract

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Conflicts with this document are defects. Fix them here first.

## Scope

What an identity provider implements and what the host keeps. A provider verifies a login and manages its own side of a tenant; the host owns every route, binding, secret and audit record, and go-qrdb's stored mappings alone set roles.

## The contract

The contract is the protobuf service `IdentityProvider` in `api/proto/idp/idp.proto`. A provider implements its generated `IdentityProviderServer`:

| RPC | What the provider does |
|---|---|
| `VerifyLogin` | Verify one login (an OIDC ID token or a SAML assertion) and return the claims it proves; a login it cannot verify is refused with no claims. |
| `OnboardTenant` | Create or reuse the tenant's application and groups at the provider, and return what the host needs to register the tenant's federation provider. |
| `OffboardTenant` | Remove the tenant's application and the groups created for it. A group marked `existed`, or used by another application, is kept; a client ID that names no application is refused. |
| `Health` | Report whether the provider can serve the tenant's organisation. |

The host hands the provider the secret (`ProviderCredential`) in each `OnboardTenant`, `OffboardTenant` and `Health` request. The provider uses it for that call only and never stores it. A `VerifyLogin` request carries none.

A provider returns claims only: the contract has no call that writes a role, and a user's roles come only from the stored mappings.

## Host side

- `pkg/idp` holds the `Registry` of providers by kind. `Register` refuses an invalid kind (`InvalidKindError`), a nil provider (`NilProviderError`) and a kind already registered (`DuplicateKindError`); `Lookup` of an unregistered kind returns `UnknownKindError`; `Kinds` lists the registered kinds, sorted.
- A kind is lower-case ASCII letters, digits and hyphens, starts with a letter, and is at most 63 bytes long (`okta`, for example).
- `pkg/idp/idptest` has an in-memory `Provider` that implements the contract and `RunContract`, the test every provider passes.

## Okta

Okta is the first provider. `okta.Server` (`pkg/idp/okta`, kind `okta`) implements the contract: it serves `OnboardTenant`, `OffboardTenant` and `Health`. Its `VerifyLogin` verifies nothing: it answers `Unimplemented`, or `InvalidArgument` when the request holds no login. Okta logins are verified by the host's own OIDC federation.

The host does not use the contract yet: it builds no `Registry` and registers no provider. `OktaOnboarder.OnboardTenant` in `pkg/iam` calls the provisioner of `pkg/idp/okta` directly, and no command or route reaches it. Routing Okta through the contract, with an import guard so that no package outside the provider imports it, is planned (SPEC row `identity-provider`), and so is moving it to its own repository (`extract-okta`).

## Acceptance

Planned, not met yet: login, tenant onboarding and tenant offboarding pass through the contract with Okta and, in the same tests, with a second provider written as a test double; a provider that returns a role outside the stored mappings changes no role.

Seam (consumer row): go-qrdb `idp-role-mapping`. Depends on `oauth2-oidc`.
