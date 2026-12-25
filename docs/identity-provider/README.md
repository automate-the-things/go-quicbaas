# Identity provider contract

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-19
> Conflicts with this document are defects. Fix them here first.

## Scope

What an identity provider implements and what the host keeps. A provider verifies a login and manages its own side of a tenant; the host owns every route, binding, secret and audit record, and go-qrdb's stored mappings alone set roles. Okta is the first provider; every later one implements the same contract.

## Acceptance

An identity provider is one contract with four parts: verify a login and return verified claims (OIDC or SAML), onboard a tenant at the provider (create the application and its groups, and register the mappings through go-qrdb's call), offboard a tenant, and report health. The host owns the routes, the tenant binding, the secrets and the audit record. A provider returns claims only: it has no call that writes a role, and a user's roles come only from the stored mappings

Okta is the first provider and is reached only through this contract: no package outside the provider's own imports it, proven by an import guard, so moving it to its own repository changes no caller (`extract-okta`)

Acceptance: login, tenant onboarding and tenant offboarding pass through the contract with Okta and, in the same tests, with a second provider written as a test double; a provider that returns a role outside the stored mappings changes no role

Seam (consumer row): go-qrdb `idp-role-mapping`

Depends on `oauth2-oidc`
