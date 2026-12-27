# Multi-Tenancy — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented guide to running more than one tenant on one deployment.
> Feature folder: `docs/multi-tenancy/`.

A tenant is the unit of isolation: identities, policies, data and, if you
choose it, an encryption barrier of its own.

## Prerequisites

- IAM enabled; tenants are IAM objects.
- A principal holding the tenant-management permissions. `api.md` maps each
  route to its `resource:action`.
- A decision, made before the first tenant is created, about whether tenants
  share the system barrier or get their own. See below.

## The two isolation postures

**Shared barrier.** Every tenant's data rests under the system barrier. Tenants
are separated by identity, policy and key scoping, not by cryptography an
operator cannot reach. `iam tenant barrier` calls are rejected as entitlement
violations, because the tenant has no barrier. `iam tenant create` and
`iam tenant provision` make tenants of this kind.

**Dedicated barrier.** The tenant has its own barrier, under its own seal
strategy and credentials. An infrastructure operator holding neither the
passphrase nor a Shamir quorum cannot unseal it, and while it is sealed the
tenant's data is unreadable. Sealing it touches no other tenant.

Use the first when all tenants are yours. Use the second when an operator must
be unable to read a tenant's data.

## First run

```bash
# Create a tenant.
quicbaas iam tenant create acme-corp --name "Acme Corp"

# Confirm it.
quicbaas iam tenant get acme-corp

# Work as that tenant.
quicbaas --tenant acme-corp iam user list
```

`--tenant` defaults to `system`. Check it first when data you just wrote seems
to be missing.

## Common tasks

### Provision a tenant with its first admin

When public registration is off, a system admin onboards a tenant by
provisioning it. The tenant and its first admin are created in one call
(`POST /api/v1/tenants/{tenant_id}/provision`, or `TenantClient.Provision` in
the SDK, or `quicbaas iam tenant provision` on the command line; see
[cli.md](cli.md)).

Provisioning accepts only `"isolation_type": "prefix"`: the tenant
shares the system barrier and its IAM is readable as soon as it exists. An
empty isolation type means `barrier`, and `barrier`, `volume` and `raft` are
all refused with `ProvisionBarrierIsolationError` before anything is written.
Those types keep the tenant's IAM behind its own barrier, which stays sealed
until the tenant admin initializes it, and qrdb cannot yet hold that admin
anywhere outside the barrier. QuicBaaS does not initialize or unseal a
tenant barrier for the admin, so it refuses the request rather than create a
tenant nobody can log in to.

The admin enrolls in one of two ways:

- **`cert`** (the default): supply the admin's CSR, and the response returns
  the signed certificate. The CSR is checked before anything is written: it
  must be a PEM `CERTIFICATE REQUEST` whose signature verifies, over an RSA
  key of at least 2048 bits, an ECDSA P-256, P-384 or P-521 key, or an
  Ed25519 key. Otherwise provisioning fails with
  `ProvisionAdminCSRInvalidError` or `ProvisionAdminCSRKeyError`. The
  certificate is ready for login: provisioning enrolls it as the admin's
  `mtls` login factor, so `quicbaas auth login --method mtls` works with it
  straight away. If signing, binding or that enrollment fails, provisioning
  fails, returns no certificate and deletes the admin it created, so you can
  simply retry. The cleanup finishes even if your request is canceled or
  times out meanwhile. It never deletes the tenant: qrdb retires a deleted
  tenant ID for good, so the retry could not reuse it. The tenant may also
  already hold an admin that a concurrent provision of the same ID created.
  The cleanup deletes only the account this call created, never one a
  concurrent call created. If the cleanup fails too, provisioning fails with
  `TenantProvisionRollbackError`.
- **`invite`**: the admin is created pending, and the response returns a
  one-time invite token. Hand the token to the admin out of band. The admin
  then activates it with a passkey or a PIV certificate. From the SDK, call
  `InviteClient.GetInvite`, then `ActivateFIDO2Begin` and
  `ActivateFIDO2Finish`, or `ActivatePIV`. Each call takes the tenant ID and
  the token. The calls need no bearer token and work over REST, gRPC, Unix
  and the embedded transport. MCP has no invite tools. Activating with a
  PIV certificate also enrolls that certificate as an `mtls` login factor.

Provisioning an existing tenant again in `cert` mode issues no new
certificate and returns the existing admin's ID, but only when the account
named by the admin username really is the admin:

- it must be active and hold the tenant-admin role, or provisioning fails
  with `TenantAdminAccountMismatchError`, which reports its lifecycle and
  whether it holds the role. An ordinary or disabled account holding the
  name is never reported as the admin;
- it must have an active login factor, or provisioning fails with
  `TenantAdminLoginCredentialMissingError`.

Either way, fix or delete the account (or delete the tenant), then provision
again. See
[`api.md`](api.md) for the transports, and
[`../iam/api.md`](../iam/api.md) for the request and response fields.

### Give a tenant its own barrier

The isolation type is fixed when the tenant is created. A tenant made with
`iam tenant create` has no barrier of its own, and `init` is refused for it. A
tenant with isolation type `barrier`, `volume` or `raft` is created through the
[API](api.md#tenant-lifecycle) with the `isolation_type` field, and its barrier
is then initialized with a credential of that tenant:

```bash
printf '%s' "$PP" | quicbaas iam tenant barrier init --tenant acme-corp \
    --strategy passphrase --passphrase-stdin
quicbaas iam tenant barrier status --tenant acme-corp
```

### Unseal a tenant after a restart

```bash
printf '%s' "$PP" | quicbaas iam tenant barrier unseal --tenant acme-corp --passphrase-stdin

# Or, with a Shamir quorum, once per officer:
printf '%s' "$SHARE" | quicbaas iam tenant barrier unseal-share --tenant acme-corp --share-stdin
quicbaas iam tenant barrier officer status --tenant acme-corp
```

A tenant barrier under a passphrase or a Shamir quorum is **sealed after every
restart** until somebody unseals it. Its data is unreachable in the meantime.

### Offboard a tenant

```bash
quicbaas iam tenant delete acme-corp --yes
```

This deletes the tenant's users, prompts and IAM record, and retires the tenant
ID for good. To stop access without deleting, seal the barrier of a tenant that
has its own; sealing can be undone by unsealing:

```bash
quicbaas iam tenant barrier seal --tenant acme-corp --yes
```

## What is isolated, and what is not

| Isolated per tenant | Shared across tenants |
|---|---|
| Identities, groups, roles, policies | The server process and its listeners |
| Data under a dedicated barrier | Data under a shared barrier (logically separated only) |
| Tenant-scoped keys | The system barrier and control plane |
| Audit events, by tenant scope | Host resources: CPU, memory, disk, connection limits |

Object storage confines each request to the caller's own tenant. The embedding
cache is not separated by tenant; see
[`../embeddings/architecture.md`](../embeddings/architecture.md).

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Data written a moment ago is not visible | `--tenant` differs between the two commands. It defaults to `system`. |
| `iam tenant barrier` calls rejected | The tenant is on the shared barrier and has none of its own, or the credential belongs to another tenant. |
| `iam tenant create` fails | `--name` is required. |
| A tenant's data is unreachable after a restart | Its dedicated barrier is sealed. Unseal it. |
| Unseal fails with a correct passphrase | The tenant's strategy is Shamir, not passphrase. Check `officer status` and collect a quorum with `unseal-share`. |
| Creating or inviting a user, or a first federated sign-in, fails with a `users` quota error | The tenant holds as many users as its `max_users` setting allows. Remove users or raise the limit; `0` means no limit. Existing users are not affected. |
| A deleted tenant's ID is refused | A deleted ID is retired for good. Use another one. |

## What this feature does not do

- **No CPU, memory or connection limits per tenant.** Those are per process.
  Storage, key, user, database and similar limits do exist per tenant; see
  [engineering.md](engineering.md#tenant-entitlements-and-quotas).
- **No tenant-level network isolation.** All tenants share the listeners.
- **No queries across tenants.** Each request acts in one tenant.
