# Multi-Tenancy — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/multi-tenancy/`.

How to read the tables:

- **Unix** serves the gRPC column over `AF_UNIX`, and **QUIC** serves the REST
  column over HTTP/3, so neither has a column of its own. Where the gRPC column
  has a method, Unix has it too.
- **Embedded** is the `service/method` key the SDK's embedded transport accepts.
- `MISSING` means the transport does not offer the capability.
- Where a request names a tenant, a tenant's own principal may name only its own.
  A system principal with the permission may name any tenant, except where this
  page says otherwise.

Request and response fields: [../iam/api.md](../iam/api.md#tenants).

## Tenant lifecycle

The gRPC methods belong to `IAMService`. The SDK client is `TenantClient` in
`sdk/go/client/iam`, with the methods named in the Embedded column.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| List | `GET /api/v1/tenants/` | `ListTenants` | `quicbaas_iam_tenant_list` | `quicbaas.IAM.Tenant/List` | `tenants:list` |
| Create | `POST /api/v1/tenants/` | `CreateTenant` | `quicbaas_iam_tenant_create` | `quicbaas.IAM.Tenant/Create` | `tenants:create` |
| Read | `GET /api/v1/tenants/{tenant_id}` | `GetTenant` | `quicbaas_iam_tenant_get` | `quicbaas.IAM.Tenant/Get` | `tenants:read` |
| Update | `PUT /api/v1/tenants/{tenant_id}` | `UpdateTenant` | `quicbaas_iam_tenant_update` | `quicbaas.IAM.Tenant/Update` | REST and gRPC `tenants:create`; MCP `tenants:update` |
| Delete | `DELETE /api/v1/tenants/{tenant_id}` | `DeleteTenant` | `quicbaas_iam_tenant_delete` | `quicbaas.IAM.Tenant/Delete` | `tenants:delete` |
| Provision with a first admin | `POST /api/v1/tenants/{tenant_id}/provision` | `ProvisionTenant` | `quicbaas_iam_tenant_provision` | `quicbaas.IAM.Tenant/Provision` | `tenants:create` |

`POST /api/v1/tenants/` requires `id` and `name`, and takes `settings`,
`quotas`, `isolation_type`, `engine_quotas` and `engine_entitlements`. An
unknown field inside the last two is refused. A create or an update that sets
`description`, `metadata` or `status` is refused with `400`, because a tenant
stores none of them.

## Quotas, entitlements and the tenant barrier

The gRPC methods belong to `quicbaas.tenant.v1.TenantBarrier`. The embedded
transport has no key for these capabilities. An embedding host sets engine
quotas and entitlements when it creates the tenant, or uses the go-qrdb tenant
client that `Client.TenantMgmt()` returns.

| Capability | REST and QUIC, under `/api/v1/tenants/{tenant_id}` | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| Update engine quotas | `PATCH /quotas` | `UpdateQuotas` | `qrdb_tenant_update_quotas` | MISSING | `tenants:set_quotas` |
| Update entitlements | `PATCH /entitlements` | `UpdateEntitlements` | `qrdb_tenant_update_entitlements` | MISSING | `tenants:set_entitlements` |
| Barrier status | `GET /barrier/status` | `Status` | `qrdb_tenant_barrier_status` | MISSING | `tenant_barrier:status` |
| Initialize the barrier | `POST /barrier/init` | `Init` | `qrdb_tenant_barrier_init` | MISSING | `tenant_barrier:init` |
| Unseal | `POST /barrier/unseal` | `Unseal` | `qrdb_tenant_barrier_unseal` | MISSING | `tenant_barrier:unseal` |
| Seal | `POST /barrier/seal` | `Seal` | `qrdb_tenant_barrier_seal` | MISSING | `tenant_barrier:seal` |
| Enable encryption | `POST /barrier/enable-encryption` | `EnableEncryption` | `qrdb_tenant_barrier_enable_encryption` | MISSING | `tenant_barrier:enable_encryption` |

The verbs that change a tenant barrier accept only a principal of that tenant.
A system principal is refused with 403 and may read the status only.

`Unseal` does not take the shares of a Shamir barrier. Each holder submits
their own share with go-qrdb's
`POST /v1/tenants/{tenant_id}/barrier/quorum/begin` and
`POST /v1/tenants/{tenant_id}/barrier/quorum/submit`.

A successful `POST /barrier/init` with strategy `passphrase` leaves the barrier
initialized and unsealed: `GET /barrier/status` then reports `sealed: false`,
`initialized: true` and strategy `passphrase`.

`GET` and `PUT /api/v1/tenants/{tenant}/quotas`, and
`GET /api/v1/tenants/{tenant}/usage`, are object storage quotas and usage, not
engine quotas.

## Invite activation

A pending user, including a tenant admin provisioned in `invite` mode,
activates with a one-time token. The token is the credential, so these
capabilities need no permission. The REST paths start with
`/api/v1/iam/{tenant_id}/invites/{token}`; the gRPC methods belong to
`IAMService`.

| Capability | REST and QUIC | gRPC and Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| Read the invite | `GET` (the path above) | `GetInvite` | MISSING | `quicbaas.IAM.Invite/GetInvite` | public |
| Begin passkey activation | `POST …/activate/fido2/begin` | `ActivateFIDO2Begin` | MISSING | `quicbaas.IAM.Invite/ActivateFIDO2Begin` | public |
| Finish passkey activation | `POST …/activate/fido2/finish` | `ActivateFIDO2Finish` | MISSING | `quicbaas.IAM.Invite/ActivateFIDO2Finish` | public |
| Activate with a PIV certificate | `POST …/activate/piv` | `ActivatePIV` | MISSING | `quicbaas.IAM.Invite/ActivatePIV` | public |

Request, response and error fields:
[../iam/api.md](../iam/api.md#invite-activation).
