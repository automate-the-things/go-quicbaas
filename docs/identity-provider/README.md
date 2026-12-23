# Identity provider contract

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Conflicts with this document are defects. Fix them here first.

## Scope

What an identity provider implements and what the host keeps. A provider verifies a login and manages its own side of a tenant; the host owns every route, binding, secret and audit record, and go-qrdb's stored mappings alone set roles.

## The contract

The contract is the protobuf service `IdentityProvider` in `api/proto/idp/idp.proto`. A provider implements its generated `IdentityProviderServer`:

| RPC | What the provider does |
|---|---|
| `VerifyLogin` | Verify one login (an OIDC ID token or a SAML assertion) and return the claims it proves; a login it cannot verify is refused with no claims. |
| `OnboardTenant` | Create or reuse the tenant's application and groups at the provider, and return what the host needs to register the tenant's federation provider. |
| `OffboardTenant` | Remove the tenant's application and groups at the provider. |
| `Health` | Report whether the provider can serve the tenant's organisation. |

The host hands the provider the secret for each call (`ProviderCredential`); the provider stores none.

A provider returns claims only: the contract has no call that writes a role, and a user's roles come only from the stored mappings.

## Host side

- `pkg/idp` holds the `Registry` of providers by kind. `Register` refuses an invalid kind (`InvalidKindError`), a nil provider (`NilProviderError`) and a kind already registered (`DuplicateKindError`); `Lookup` of an unregistered kind returns `UnknownKindError`; `Kinds` lists the registered kinds, sorted.
- A kind is lower-case ASCII letters, digits and hyphens, starts with a letter, and is at most 63 bytes long (`okta`, for example).
- `pkg/idp/idptest` has an in-memory `Provider` that implements the contract and `RunContract`, the test every provider passes.

## Okta

Okta is the first provider. Today Okta onboarding is reached through `OktaOnboarder.OnboardTenant` in `pkg/iam`, which provisions through `pkg/iam/oktaprovision`; no Okta `IdentityProviderServer` is registered with the host yet. Routing Okta through the contract, with an import guard so that no package outside the provider imports it (`extract-okta`), is planned.

## Acceptance

Login, tenant onboarding and tenant offboarding pass through the contract with Okta and, in the same tests, with a second provider written as a test double; a provider that returns a role outside the stored mappings changes no role.

Seam (consumer row): go-qrdb `idp-role-mapping`. Depends on `oauth2-oidc`.
