### Security

- A system-tenant caller that names another tenant in a REST URL is refused
  with 403 for that tenant's users, roles, sessions, applications, policies
  and identity providers, writes included (#2890). It may still read, update
  and delete the tenant record and set its quotas. gRPC and MCP refuse it for
  that tenant's data as well, and every transport refuses it for that
  tenant's secrets and certificates, whether or not the tenant has an owner.
- The system tenant may create one kind of user in another tenant: a pending
  account that holds only the tenant's administrator role, while the tenant
  has no active owner (#2890). Provisioning a tenant that already has an
  active owner is refused with 403.
- An active user who is the tenant's administrator through a role binding
  counts as its owner, and another tenant's administrator role is refused in
  a first-owner invite (#2890). A certificate-mode provision checks for an
  owner again after the certificate is enrolled, and deletes the
  administrator it created when one has appeared.
- An administrator invite is activated only while the tenant has no other
  active owner, unless the tenant itself issued the invite (#2890). Invites
  issued before this release record no issuer: in a tenant that has an active
  owner, issue them again.
- Rotating an application's client secret is refused with 403 unless the
  caller can grant every scope the client holds, as a change of the client's
  credential already is (#2890). A refused rotation leaves the old secret
  valid.
- Changing an OAuth client's token endpoint auth method, certificate
  thumbprint, JWK Set or JWK Set address through REST, gRPC or MCP takes
  `tenants:create` besides `apps:update`, and the caller must be able to
  grant every scope the client holds (#2890).

### Changed

- The REST routes under `/api/v1/tenants/{tenant_id}` ask for a grant on the
  resource they act on (#2890). A caller that holds only `tenants:create`,
  `tenants:read` or `tenants:delete` is refused with 403 on these routes:
  - `/apps/`: `apps:list`, `apps:read`, `apps:create`, `apps:update` or
    `apps:delete`. Rotating a client secret takes `tenants:update`, which
    the tenant's Admin holds, on REST, gRPC and MCP.
  - `/policies/`: `iam_policies:list`, `iam_policies:read`,
    `iam_policies:create`, `iam_policies:update` or `iam_policies:delete`.
    Test, validate, simulate and effective permissions take
    `iam_policies:test`. The family is not `policies:*`, which is a tenant's
    signed policy documents.
  - `/providers/`: `identity_providers:list`, `identity_providers:read`,
    `identity_providers:create`, `identity_providers:update` or
    `identity_providers:delete`.
  - `/roles/`: `roles:list`, `roles:read`, `roles:create`, `roles:update` or
    `roles:delete`. Reconciling the built-in roles takes `roles:create`.
- These routes under `/api/v1/tenants/{tenant_id}` keep a tenant-level grant
  (#2890): `GET` of the tenant (`tenants:read`), `PUT` of the tenant and
  `POST .../provision` (`tenants:create`), `DELETE` of the tenant
  (`tenants:delete`), `PATCH .../entitlements` (`tenants:set_entitlements`),
  `PATCH .../quotas` (`tenants:set_quotas`), `POST
  .../apps/{client_id}/rotate-secret` (`tenants:update`), and `GET
  .../users/{user_id}/gdpr/export/{export_id}` and its `/download`
  (`tenants:read`).
- These REST routes keep their grant too (#2890): creating an account link,
  `POST /api/v1/tenants/{tenant_id}/users/{user_id}/links/`
  (`federation:link`), OAuth client validation, `POST
  /api/v1/iam/validate-client` (`tenants:read`), and OAuth dynamic client
  registration, `POST /oauth2/register/` (`tenants:create`).
- The gRPC methods for applications, policies and identity providers, and the
  MCP tools for applications, policies and for reading, listing and deleting
  identity providers, take the same grants as those REST routes (#2890).
- The built-in tenant administrator role holds the new `apps:*`,
  `iam_policies:*` and `identity_providers:*` grants, and existing tenants get them at the next
  start (#2890). Add them to a custom role that manages these resources.
- `quicbaas iam mfa verify` takes the tenant and the user of the enrollment in
  `--tenant` and `--user`, and the Go SDK's `CompleteMFAEnrollment` takes the
  tenant ID and the user ID before the enrollment ID (#2890). `--user` is
  required; without `--tenant` the command names the system tenant.
