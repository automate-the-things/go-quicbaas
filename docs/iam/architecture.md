# IAM — Architecture

> **Status: NORMATIVE** · Last verified: 2026-10-13
> Design, component boundaries and data flow. Feature folder: `docs/iam/`.

## Delegation to go-qrdb (locked)

QuicBaaS **composes** go-qrdb and go-xkms through the qrdb SDK (`go-qrdb/sdk/go`) and adds multi-protocol transports plus OIDC / OAuth2 on top. It does **not** own a user model, mTLS cert-binding scheme, barrier, or bootstrap — those are qrdb's, consumed via the SDK:

| Capability | Owner | quicbaas consumes via |
|------------|-------|------------------------|
| User/identity model (`User`, RoleBindings, ABAC, factors); `iam.User.ID` is qrdb's uint64 Snowflake as assigned, zero meaning "not created yet", JSON-encoded as a decimal string; admin assignments, impersonation, GDPR `RequestedBy` and the token `uid` claim carry the same id | go-qrdb `pkg/user` | `sdk.User` / `sdk/go/types_user.go` |
| Roles (role store, permission resolution, built-in role reconcile) | go-qrdb `pkg/role` | `QRDBRoleServicer` / `QRDBEmbeddedServicers.Role` (embedded transport) |
| mTLS cert-binding identifier (SPKI SHA-256 thumbprint) | go-qrdb | `sdk.ComputeSPKIThumbprint` |
| First-boot + admin-mTLS enrollment | go-qrdb `pkg/firstboot` | `sdk.FirstBootInitialize` |
| Barrier (none/passphrase/shamir; system + per-tenant) | go-qrdb `pkg/seal` | `Security().Barrier()` |
| Ceremony (Shamir M-of-N) | go-qrdb `pkg/ceremony` | `Security().Ceremony()` |
| Hardware factors + CA | go-xkms | registered into qrdb via composer; `Security().Auth()` / `.Certificate()` |

What QuicBaaS adds on top of the qrdb user:

- **OIDC / OAuth2** — token issuance/consumer flows whose subjects are qrdb users; OAuth2 clients are a principal kind on the qrdb tenant model.
- **Multi-protocol transports** — REST / gRPC / QUIC / MCP / Unix surfacing the qrdb barrier/ceremony/credentials and the auth model.
- **Policy administration + PEP gRPC service** — the decisions themselves are go-qrdb's; see [Authorization (ABAC) and the PEP](#authorization-abac-and-the-pep).

QuicBaaS's identity store implements qrdb's `CertBinder` and user-store seams; admin/tenant-admin certs are bound by the qrdb SPKI thumbprint (the old `SOCertSPKIThumbprint` fork was deleted). The system admin provisions a tenant minimally (control plane); the tenant admin self-bootstraps their own barrier and data plane.

**Enrollment mechanisms, by scope.** System-level enrollment — the system admin
at first boot, and every Security Officer or custodian in a Shamir ceremony —
is **certificate-based, always, with no invite tokens**: those identities guard
barrier material. Three cert paths exist, selected by which inputs first-boot
receives: CSR-sign (the admin keeps the private key), generate-and-distribute
(the CA emits the bundle), and **adopt-presented** (the admin presents a
certificate they already hold, typically on a PIV card, validated against a
configured pool — nothing is issued).

The **initial tenant admin** may enrol by either the certificate paths above or
a single-use invitation whose redemption binds their first auth factor. Both
end in a tenant-scoped admin identity the system admin cannot use. Ordinary
users always enrol by invitation, because a brand-new user holds no credential
to authenticate with while enrolling their first one.


## System Overview

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                              QuicBaaS                                        │
│                    (Single Binary, Modular Features)                        │
├─────────────────────────────────────────────────────────────────────────────┤
│                                                                              │
│  ┌────────────────────────────────────────────────────────────────────────┐ │
│  │                         IAM Module (pkg/iam/)                          │ │
│  │                        [Enabled via config]                            │ │
│  │                                                                         │ │
│  │  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐   │ │
│  │  │   Tenant    │  │  Identity   │  │  WebAuthn   │  │   OAuth2/   │   │ │
│  │  │  Manager    │  │   Store     │  │   FIDO2     │  │    OIDC     │   │ │
│  │  │             │  │             │  │             │  │             │   │ │
│  │  │ - Isolation │  │ - Users     │  │ - Register  │  │ - Provider  │   │ │
│  │  │ - Quotas    │  │ - Roles     │  │ - Authn     │  │ - Consumer  │   │ │
│  │  │ - Settings  │  │             │  │ - Creds     │  │ - Tokens    │   │ │
│  │  └─────────────┘  └─────────────┘  └─────────────┘  └─────────────┘   │ │
│  └────────────────────────────────────────────────────────────────────────┘ │
│                                         │                                    │
│                                         │ policies synced / checks sent      │
│                                         ▼                                    │
│  ┌────────────────────────────────────────────────────────────────────────┐ │
│  │        Embedded go-qrdb node — RBAC + ABAC authorizer, storage          │ │
│  └────────────────────────────────────────────────────────────────────────┘ │
│                                                                              │
└─────────────────────────────────────────────────────────────────────────────┘
```

## Components

### Tenant Manager

Manages multi-tenant isolation:
- Tenant CRUD operations
- Tenant settings and quotas
- Key prefix isolation (`__iam:tenant:{tenant_id}:...`)

### Identity Store

User and role management:
- User registration and profile management
- Role assignments
- Custom attributes

quicbaas keeps no groups. Identity is qrdb's, and a role binding is the
grouping it offers: the OIDC `groups` claim carries the names of the roles a
user is bound to.

### WebAuthn/FIDO2

The relying party, its ceremonies and credential stores are go-xkms's:
[WebAuthn Relying Party — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/webauthn/architecture.md).
QuicBaaS mounts it per tenant (each tenant has its own RP id and origins) and
records each registered credential as a factor in go-qrdb's auth-factor store
([Authentication Factors — Architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth-factors/architecture.md)).

### OAuth2/OIDC

Standards-compliant identity protocols:
- **Provider**: Issue tokens to registered applications
- **Consumer**: Federate identity from external providers (Google, GitHub, Azure)
- PKCE, Device Authorization, Client Credentials flows

### Authorization

See [Authorization (ABAC) and the PEP](#authorization-abac-and-the-pep).

## Data Model

All IAM data uses the reserved prefix `__iam:`:

```
Tenants:
__iam:tenant:{tenant_id}                     → Tenant config
__iam:tenant:{tenant_id}:settings            → Tenant settings

Identity:
__iam:tenant:{tenant_id}:user:{user_id}      → User record
__iam:tenant:{tenant_id}:role:{role_id}      → Role record

Credentials:
__iam:tenant:{tenant_id}:cred:{cred_id}      → WebAuthn credential
__iam:tenant:{tenant_id}:challenge:{id}      → WebAuthn challenge (TTL)

OAuth2/OIDC:
__iam:tenant:{tenant_id}:client:{client_id}  → OAuth client
__iam:tenant:{tenant_id}:token:{jti}         → Token metadata
__iam:tenant:{tenant_id}:code:{code}         → Auth code (TTL)
__iam:tenant:{tenant_id}:idp:{provider_id}   → External IdP config

Policies:
__iam:tenant:{tenant_id}:policy:{policy_id}  → Policy document

Indexes:
__iam:idx:email:{email}                      → tenant_id:user_id
__iam:idx:username:{tenant}:{name}           → user_id
```

## Authorization (ABAC) and the PEP

Authorization is go-qrdb's. Every decision goes to the embedded node's
`node.RBAC().Authorize` (`pkg/server/pep_rbac_authorizer.go`), and ABAC
policies are installed through go-qrdb's live-reload seam. The tenant is the
subject's OU. For the decision model, tenant scoping and the policy schema, see
[ABAC Authorization Decorator](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md) and
[Identity and RBAC — Architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/identity-rbac/architecture.md).

**Departures.** QuicBaaS still owns two parts of this path. The policy store
is being removed with the rest of QuicBaaS's own policy storage (SPEC `iam`
row); policy distribution through the PEP has no clean-up row yet.

- **Policy documents.** Policies live in QuicBaaS's own per-tenant
  `PolicyStorage` (`__iam:tenant:{tenant_id}:policy:{policy_id}`) under its own
  `abac.quicbaas.io/v1` schema (`pkg/iam/policy.go`). On every write,
  `pkg/server/abac_sync.go` converts the whole set to `qrdbsdk.ABACPolicy` and
  reloads it into the node.
- **PEP gRPC service.** `PEPService` (`api/proto/iam/iam.proto`,
  `pkg/api/grpc/server_pep.go`): `Check` and `CheckBatch` forward to the
  authorizer above; `Subscribe` streams a snapshot plus polled changes from
  the QuicBaaS policy store to external enforcement points.
- **Allow attribution.** An allow from `Check` names the ABAC policy and rule
  that granted it (`matched_policy`, `matched_rule`). The caller is the
  authenticated identity of the request, never the subject the check names.
  A caller sees the names only of its own tenant's policies; a system-tenant
  caller sees every name. A grant by a policy of another tenant, the system
  tenant's platform-wide policies included, is reported as
  `(system tenant policy)` or `(another tenant's policy)` with no rule name,
  and the reason names no policy; so is every grant when the request carries
  no authenticated caller bound to a tenant. An RBAC grant names no policy.

Policy simulation (`pkg/server/abac_simulator.go`) runs a candidate policy
through go-qrdb's ABAC decorator over a deny-all base.


---

## Delegated Administration & Impersonation

QuicBaaS IAM provides comprehensive delegated administration capabilities, allowing organizations to assign granular administrative privileges and enable secure user impersonation for support scenarios.

### Overview

The Admin module (`pkg/iam/admin.go`) implements:

- **Admin Assignments**: Grant administrative privileges to users with fine-grained permissions
- **Admin Roles**: Predefined roles with appropriate permission sets
- **Resource Scoping**: Limit admin access to specific tenants or resources
- **Impersonation**: Allow admins to act as users for support purposes
- **Audit Trail**: Full audit logging of all admin actions

### Admin Roles

QuicBaaS provides the following predefined admin roles:

| Role | Description |
|------|-------------|
| `super_admin` | Full administrative permission set. Tenant reach is decided by the assignment's `tenant_ids`, not the role: the assignment acts in the tenants it names, or system-tenant scope alone when `tenant_ids` is empty (go-quicbaas#357) |
| `tenant_admin` | Full access within assigned tenant(s) |
| `user_admin` | Can manage users within assigned tenant(s) |
| `policy_admin` | Can manage policies within assigned tenant(s) |
| `audit_admin` | Can view audit logs within assigned tenant(s) |
| `read_only` | Read-only access to assigned resources |

### Admin Permissions

#### Permission Categories

##### Tenant Permissions
| Permission | Description |
|------------|-------------|
| `tenant:create` | Create new tenants |
| `tenant:read` | View tenant details |
| `tenant:update` | Modify tenant settings |
| `tenant:delete` | Delete tenants |

##### User Permissions
| Permission | Description |
|------------|-------------|
| `user:create` | Create new users |
| `user:read` | View user details |
| `user:update` | Modify user profiles |
| `user:delete` | Delete users |
| `user:impersonate` | Impersonate users |
| `user:reset_mfa` | Reset user MFA |
| `user:suspend` | Suspend user accounts |
| `user:unlock` | Unlock user accounts |

##### Role Permissions
| Permission | Description |
|------------|-------------|
| `role:create` | Create roles |
| `role:read` | View roles |
| `role:update` | Modify roles |
| `role:delete` | Delete roles |
| `role:assign` | Assign roles to users |

##### Policy Permissions
| Permission | Description |
|------------|-------------|
| `policy:create` | Create policies |
| `policy:read` | View policies |
| `policy:update` | Modify policies |
| `policy:delete` | Delete policies |
| `policy:simulate` | Run policy simulations |

##### Audit & Session Permissions
| Permission | Description |
|------------|-------------|
| `audit:read` | View audit logs |
| `audit:export` | Export audit logs |
| `session:read` | View sessions |
| `session:revoke` | Revoke sessions |

##### GDPR Permissions
| Permission | Description |
|------------|-------------|
| `gdpr:export` | Process data export requests |
| `gdpr:delete` | Process data deletion requests |
| `consent:manage` | Manage user consents |

### Admin Assignments

#### Creating an Assignment

```bash
# REST API
curl -X POST https://quicbaas:8080/api/v1/admin/assignments \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "user_id": "admin_user_123",
    "admin_role": "tenant_admin",
    "tenant_ids": ["acme-corp", "widgets-inc"],
    "granted_by": "super_admin_001",
    "expires_at": "2026-01-01T00:00:00Z"
  }'

# CLI
quicbaas iam admin assignment create \
  --user admin_user_123 \
  --role tenant_admin \
  --tenant-ids acme-corp,widgets-inc \
  --denied-permissions user:delete \
  --granted-by super_admin_001 \
  --expires-at 2026-01-01T00:00:00Z
```

#### Assignment Options

| Field | Description |
|-------|-------------|
| `user_id` | User receiving admin privileges |
| `admin_role` | Predefined admin role |
| `tenant_ids` | Tenants this assignment applies to, named explicitly. Empty scopes the assignment to the SYSTEM tenant alone (unscoped and system-tenant checks only) — it does NOT mean every tenant, and there is no all-tenants sentinel (go-quicbaas#357) |
| `permissions` | Additional permissions beyond role defaults |
| `denied_permissions` | Explicitly denied permissions |
| `resource_scopes` | Limit access to specific resources |
| `expires_at` | When the assignment expires |
| `granted_by` | Admin who created the assignment |

An update changes only the fields it carries. A field that is left out keeps its
stored value, including `active`, `expires_at` and `tenant_ids`. The one
exception is `active` in a gRPC update without a mask, described below.

An update cannot clear `tenant_ids`: an assignment with no tenants has the scope
of the system tenant. An empty list is refused as invalid input, for a caller of
the system tenant too, and the stored assignment stays as it was. `metadata`
entries are merged into the stored ones.

On gRPC, `update_mask` names the fields an update changes. A named list that is
empty clears the stored one, except `tenant_ids`, which is refused. A mask that
names `metadata` without an entry is refused, because it would change nothing.
The Go SDK always sends the mask. An update without a mask, from a client built
before the mask existed, always applies `active`, and an absent `active` is
`false`: it deactivates the assignment.

Upgrade the servers before the Go SDK and the CLI. A server built before the
mask existed ignores it and applies the absent `active` as `false`, so an
ordinary gRPC update from a new client deactivates the assignment.

The Go SDK sets `denied_permissions` and `resource_scopes` through
`AdminConstraints.DeniedOperations` and `AdminConstraints.ResourceFilters`, and
returns the stored ones in the same two fields. An assignment stores no other
constraint. The SDK refuses a create or update that sets `RequiresMFA`,
`RequiresApproval`, `ApproverIDs`, a time window, an IP allowlist, a daily limit,
a ticket requirement, allowed operations or resource filter tags, with an
`AdminAssignmentFieldNotStoredError` that names the fields. The error matches
`ErrAdminAssignmentFieldNotStored` and is an invalid-input error. Nothing is sent.

A request passed to a transport as a map can also name `denied_permissions` and
`resource_scopes` directly. It is refused when it has a constraint with an
unknown name, or both forms of a limit and they differ.

#### Resource Scoping

Limit admin access to specific resources within tenants:

```json
{
  "resource_scopes": [
    {
      "resource_type": "user",
      "resource_pattern": "user:engineering-*"
    },
    {
      "resource_type": "role",
      "resource_pattern": "role:team-*"
    }
  ]
}
```

Patterns support:
- Exact match: `user:john.doe`
- Prefix wildcard: `user:engineering-*`
- Suffix wildcard: `*-admin`

Impersonation is checked against the target user as resource type `user` and the
target's user ID. An assignment with resource scopes allows it only when a `user`
scope matches that ID, for example `user:50001` or `user:*`.

#### Managing Assignments

```bash
# List assignments
quicbaas iam admin assignment list --user-id admin_user_123

# Get assignment details
quicbaas iam admin assignment get --assignment-id adm_abc123

# Update assignment
quicbaas iam admin assignment update --assignment-id adm_abc123 \
  --denied-permissions user:delete --active=false

# Delete assignment
quicbaas iam admin assignment delete --assignment-id adm_abc123
```

The CLI and the Go SDK do not change the role of an assignment: `update` refuses
`--role`. Delete the assignment and create one with the new role. `update` also refuses an empty
`--tenant-ids`, `--permissions` or `--denied-permissions`, because its request
cannot clear a list.

#### Check Permission

```bash
# REST API
curl -X POST https://quicbaas:8080/api/v1/admin/check \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "user_id": "admin_user_123",
    "permission": "user:create",
    "tenant_id": "acme-corp"
  }'

# CLI
quicbaas iam admin check \
  --user-id admin_user_123 \
  --permission user:create \
  --tenant acme-corp
```

Response:

```json
{
  "allowed": true,
  "assignment_id": "adm_abc123",
  "admin_role": "tenant_admin",
  "reason": "granted by assignment adm_abc123"
}
```

### Impersonation

Impersonation allows administrators to act as another user for support purposes. All actions during impersonation are fully audited.

#### Starting Impersonation

```bash
# REST API
curl -X POST https://quicbaas:8080/api/v1/admin/impersonation/start \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "admin_user_id": "admin_123",
    "target_user_id": "user_456",
    "tenant_id": "acme-corp",
    "reason": "Investigating support ticket #12345",
    "duration": "1h"
  }'

# CLI
quicbaas iam admin impersonate start \
  --target-user user_456 \
  --tenant acme-corp \
  --reason "Support ticket #12345" \
  --duration 1h
```

#### Requirements

- Admin must have `user:impersonate` permission
- Admin's assignment must name the target user's tenant explicitly in
  `tenant_ids` (an empty-`tenant_ids` assignment — the firstboot
  super_admin's shape — reaches only system-tenant users; a system-tenant
  principal is therefore denied impersonation of tenant users by default,
  and the one break-glass path is an assignment explicitly scoped to that
  tenant — go-quicbaas#357)
- The target must resolve as a real user of the target tenant through the
  identity store before any session is minted; a deployment without a
  target resolver wired cannot impersonate at all (fails closed)
- A reason is required for audit purposes
- Duration defaults to 1 hour if not specified

#### Ending Impersonation

```bash
# REST API
curl -X POST https://quicbaas:8080/api/v1/admin/impersonation/{session_id}/end \
  -H "Authorization: Bearer $TOKEN"

# CLI
quicbaas iam admin impersonate end --session-id imp_abc123
```

#### Active Impersonations

```bash
# List active impersonation sessions
quicbaas iam admin impersonate list --admin-user admin_123
```

#### Impersonation Session

```json
{
  "id": "imp_abc123",
  "admin_user_id": "admin_123",
  "target_user_id": "user_456",
  "tenant_id": "acme-corp",
  "reason": "Support ticket #12345",
  "started_at": "2025-01-15T10:00:00Z",
  "expires_at": "2025-01-15T11:00:00Z",
  "ended_at": null,
  "audit_log_id": "audit_xyz789"
}
```

### Audit Events

All admin operations generate audit events:

| Event | Description |
|-------|-------------|
| `admin.assignment.create` | Admin assignment created |
| `admin.assignment.update` | Admin assignment modified |
| `admin.assignment.delete` | Admin assignment removed |
| `admin.impersonation.start` | Impersonation session started |
| `admin.impersonation.end` | Impersonation session ended |

#### Audit Details

Impersonation events include:
- Admin user ID
- Target user ID
- Tenant context
- Reason for impersonation
- Session duration

### Role Permission Matrix

| Role | Tenant | User | Role | Policy | Audit | Session | GDPR |
|------|--------|------|------|--------|-------|---------|------|
| `super_admin` | CRUD | CRUD+I | CRUD+A | CRUD+S | R+E | R+V | Full |
| `tenant_admin` | RU | CRUD | CRUD+A | CRUD+S | R | R+V | Full |
| `user_admin` | - | CRUD | R+A | - | - | - | - |
| `policy_admin` | - | - | - | CRUD+S | - | - | - |
| `audit_admin` | - | - | - | - | R+E | - | - |
| `read_only` | R | R | R | R | R | R | - |

Legend: C=Create, R=Read, U=Update, D=Delete, I=Impersonate, A=Assign, S=Simulate, E=Export, V=Revoke

### Protocol Support

Admin operations are available via all protocols:

| Protocol | Implementation |
|----------|---------------|
| REST API | `pkg/api/rest/iam_admin.go` |
| gRPC | `pkg/api/grpc/server_iam.go` |
| MCP | `pkg/api/mcp/tools_iam_admin.go` |
| CLI | `cmd/quicbaas/iam_admin.go` |

### Security Considerations

1. **Least Privilege**: Assign the minimum role required for the task
2. **Time-Limited**: Use expiration dates for temporary access
3. **Resource Scoping**: Limit access to specific resources when possible
4. **Audit Review**: Regularly review admin actions in audit logs
5. **Impersonation Justification**: Always require and review impersonation reasons
6. **Session Limits**: Keep impersonation sessions short (1 hour default)


---

## Passwordless Authentication

QuicBaaS uses hardware-backed, phishing-resistant authentication exclusively. No user passwords are supported. All identity verification relies on hardware security keys, trusted platform modules, or platform authenticators (biometric/PIN).

### Why Passwordless

- **Phishing Resistant**: Credentials are bound to origin; attackers cannot intercept or replay them.
- **Hardware Attestation**: FIDO2/WebAuthn and TPM enable cryptographic proof of authenticator identity.
- **Standards Aligned**: Meets NIST 800-63B AAL3 (Authenticator Assurance Level 3) and FedRAMP requirements.
- **Zero Shared Secrets**: No password databases to breach; each authenticator holds its private key.

### Identity Matrix

| Identity Type | Auth Method | Hardware Requirement | Protocol |
|---|---|---|---|
| Human user | WebAuthn (passkey or security key) | FIDO2 authenticator (platform or roaming) | CTAP2/WebAuthn |
| Service account (cloud-native) | TPM IDevID + mTLS | TPM 2.0 | TLS 1.3 + RFC 8705 |
| Service account (on-prem) | xkey-issued mTLS cert | Hardware token (Trusted Platform Module) | TLS 1.3 + RFC 8705 |
| Service account (admin-minted) | mTLS client certificate (manual enrollment) | External PKI or admin distribution | TLS 1.3 + RFC 8705 |
| OAuth2 machine client | client_secret (RFC 6749 §2.3.1) | Not applicable | Bearer token in Authorization header |

**Note:** OAuth2 `client_secret` is **not a user password**. It is a machine credential identifying a confidential client application, as defined in RFC 6749 Section 2.3.1. Each new client app receives its own, and it can be rotated independently. Prefer TLS client authentication (`tls_client_auth` or `self_signed_tls_client_auth` per RFC 8705) when the client can present a TLS client certificate.

### User Flow: Invite → Activate → Login

#### 1. Admin Creates Pending User

```bash
quicbaas iam users create alice@example.com \
  --email alice@example.com \
  --name "Alice Smith" \
  --tenant acme-corp
```

User is created in `pending` status. No authenticator is enrolled yet.

The same call issues the user's one-time activation invite and returns it as
`invite_token`, `invite_url` and `invite_expires_at`, on every transport. The
token is opaque, stored only as a hash, and returned on this call only. Set
its lifetime with `invite_expiry_hours`: the default is 24 and the maximum is
168. If the invite cannot be issued, the create fails and no user is left
behind. A node with no invite store refuses pending creates as unavailable.
`invite_url` is omitted when the server has no origin to build it under, as
in-process, or when the issuer is an IP literal.

The tenant and the user of an invitation come from the authenticated
principal and the invite record, never from a request body (#1832,
#1836). The invite is created in the tenant the caller is
authenticated in. Over gRPC, a `tenant_id` field that names another tenant is
refused. Over REST, the URL tenant must be the caller's own (the system
administrator's IAM routes act in the tenant the URL names), and a
`tenant_id` or user id in the body is ignored. Either way, the user and its
invite get the caller's tenant and a store-assigned id. Accepting an invite is the
invitee's first login: the invitee has no credential yet, so the invite token
is the credential. It resolves only in the tenant that issued it, and the
user it activates is the one the invite record names.

#### 2. Invite URL Sent to User

Admin or system sends user an invite URL:

```
https://quicbaas.example.com/ui/#/invite/<tenant_id>/<invite_token>
```

The user accesses the link in a modern browser.

#### 3. User Enrolls Authenticator

On the invite page, user is prompted to enroll their first passkey or security key:

- **Platform Authenticator** (recommended): Touch ID (macOS/iOS), Windows Hello, Android biometric
- **Roaming Authenticator**: YubiKey, Google Titan, Solokey (USB/NFC/BLE)

Browser's WebAuthn API guides the enrollment. The authenticator creates a public–private key pair; the public key is stored in QuicBaaS, and the private key never leaves the hardware.

#### 4. User Logs In

User visits login page and selects their identity provider:

- **Sign in with Passkey**: Prompts for platform or roaming authenticator
- **Sign in with Smartcard** (if PIV is enabled): Inserts PIV card and enters PIN

No username or password field exists. The server returns a list of allowed credentials for the user after they verify their identity.

#### 5. Headless Login (CLI)

The same passkey works without a browser. `quicbaas auth login` drives the
unified login ceremony (`POST /api/v1/auth/login/begin` → CTAP2 assertion →
`POST /api/v1/auth/login/finish`) against a locally connected authenticator:

```bash
quicbaas auth login --method fido2 \
  --username admin@system.qrdb.local \
  --tenant system \
  --origin https://localhost:8443
```

The relying-party id is **not** a client flag: it is carried by the
server-issued `PublicKeyCredentialRequestOptions` the begin step returns, and
the authenticator binds the assertion to it. `--origin` is the only override,
for relying parties whose origin host differs from the RP id.

The ceremony is **tenant scoped**: the WebAuthn relying party (RP id + origins)
belongs to a tenant, so the server resolves the per-tenant relying party and
fails closed when the request carries no tenant — it never falls back to a
default tenant, which would break tenant isolation. The CLI takes that scope
from the global `--tenant` flag, which defaults to the `system` tenant.

Login resolves the factor enrolled in the qrdb auth-factor store, and **every**
WebAuthn registration path writes that factor: the server enrolls the fido2
factor as it persists the credential, so a passkey registered in the browser
(self-registration, invite activation, the IAM console) is immediately usable
for headless CLI/SDK login. `quicbaas auth factor add --type fido2` runs the
same registration ceremony from a locally connected authenticator and prints
the credential id — the factor lookup key `auth login` submits on finish.

### Service Account Flow

Service accounts (non-human identities) authenticate via **mTLS with a bound access token**.

#### Register a Service Account with Self-Signed TLS

Registration does not accept a certificate. Register the client first:

```bash
quicbaas oauth2 client register --tenant acme --name "my-app"
```

Then compute the thumbprint of the certificate, and set the authentication
method and the thumbprint in one update:

```bash
THUMBPRINT=$(openssl x509 -in /path/to/client.crt -outform DER \
  | openssl dgst -sha256 -binary | basenc --base64url | tr -d '=')

curl -X PUT https://quicbaas.example.com/api/v1/tenants/acme/apps/app_acme_ABC123 \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"token_endpoint_auth_method\": \"self_signed_tls_client_auth\", \"mtls_cert_thumbprint\": \"$THUMBPRINT\"}"
```

The response is the application. It contains:
```json
{
  "client_id": "app_acme_ABC123",
  "token_endpoint_auth_method": "self_signed_tls_client_auth",
  "mtls_cert_thumbprint": "dBjftJeZ4CVP-mB92K27uhbUJU6OvF..."
}
```

`mtls_cert_thumbprint` is the unpadded base64url SHA-256 thumbprint of the certificate. Access tokens carry it as `cnf.x5t#S256` (RFC 8705 §3.1). Every mTLS connection must present this certificate.

#### Known limits

- **go-qrdb#645 — qrdb-native `cnf.x5t#S256` platform tokens.** A request
  that presents a client certificate is decided by qrdb mTLS alone. A
  certificate-bound platform token cannot authenticate on qrdb-native routes
  until qrdb exposes authenticator ordering/composition for bearer plus mTLS.
- **go-qrdb#646 — qrdb-native `cnf.jkt` DPoP platform tokens.** DPoP-bound
  tokens are refused on qrdb-native routes until qrdb carries the DPoP proof,
  HTTP method, and canonical URI through its request context. Module-owned
  REST routes are unaffected.

#### Obtain Access Token

The client application establishes a TLS connection and requests a token:

```bash
curl -X POST https://quicbaas.example.com/oauth2/token-mtls \
  --cert /path/to/client.crt \
  --key /path/to/client.key \
  --cacert /path/to/ca.crt \
  -d "grant_type=client_credentials&client_id=app_acme_ABC123"
```

The server validates:
1. TLS connection is mutually authenticated
2. Client certificate matches the enrolled `cnf.x5t#S256`
3. Client ID is valid and not revoked

Returns:
```json
{
  "access_token": "eyJhbGciOiJSUzI1NiIsImtpZCI6IjEiLCJ...",
  "token_type": "Bearer",
  "expires_in": 3600
}
```

The token's `cnf` claim is bound to the certificate. Token theft is useless without possession of the private key.

### Trusted Computing Layer

#### FIDO2 / WebAuthn Attestation

Attestation formats, trust paths and the verification rules are go-xkms's:
[WebAuthn — Engineering](https://github.com/automate-the-things/go-xkms/blob/main/docs/webauthn/engineering.md),
[Attestation Verifier — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/attestation-verifier/architecture.md).
QuicBaaS sets the policy with `iam.webauthn.attestation_preference` and
`iam.webauthn.attestation_roots_file`, and admits authenticator models with
`iam.aaguid.mode` (`enforce`, the default, or `log_only`) and
`iam.aaguid.allowlist_file` (a curated JSON array or a FIDO MDS v3 document).
An empty allowlist under `enforce` refuses every authenticator.

#### Administrator Certificate Bindings

Binding a client certificate to an administrator — the non-interactive
`auth.bootstrap_admin_piv_cert_path` path — enrolls an **mtls auth factor**
alongside the user-side thumbprint. (The SO identity is CSR-based; the server
never holds officer private keys, so there is no server-issued SO certificate
to bind.) Both writes are required and serve different lookups:

| Write | Store | Consumer |
|---|---|---|
| mtls auth factor | qrdb `UserAuthFactor` store | the unified login ceremony (`auth login --method mtls`) |
| PIV cert thumbprint | user-side thumbprint index | the REST PIV login handler's user resolution |

The mtls factor, its credential key and the SPKI thumbprint are go-qrdb's:
[Firstboot — Architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/firstboot/architecture.md#admin-credential-paths),
[Identity and RBAC — Architecture](https://github.com/automate-the-things/go-qrdb/blob/main/docs/identity-rbac/architecture.md#the-canonical-login-key).

The enrollment happens **before** the binding is persisted. A failure to enroll
therefore leaves nothing written and the operator sees a clean no-op, rather than
a bound certificate that authenticates the TLS handshake but cannot complete a
login. Re-binding the same certificate is idempotent; binding a certificate that
is already enrolled to a *different* user fails closed.

#### TPM and xkey client certificates

A service account's client certificate is classified by the root it chains to:
`iam.mtls.tpm_ek_roots_file` (TPM Endorsement Key roots; the token gets
`amr: ["mtls","hwk"]` and `attest_method: "tpm"`) or `iam.mtls.xkey_roots_file`
(xkey-issued roots; `attest_method: "xkey"`). `tls_client_auth` clients
(RFC 8705 §2.1) chain to `security.tls_ca_file`, the same anchor set the TLS
handshake verifies against. TPM evidence
itself is go-xkms's: [TPM 2.0 — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/tpm2/architecture.md).

### id_token Claims

When a user authenticates, QuicBaaS issues an `id_token` (JWT). The example
below is the ID token of a hardware-attested login. An unattested PIV login
(`iam.piv_login.allow_unattested`) reports `amr: ["mtls"]` and no `acr`; other
ID tokens omit `acr`, `amr` and the attestation claims.

```json
{
  "sub": "user_abc123",
  "iss": "https://quicbaas.example.com",
  "aud": "client_id_xyz",
  "iat": 1234567890,
  "exp": 1234571490,
  "acr": "urn:quicbaas:auth:hardware-attested",
  "amr": ["webauthn", "hwk"],
  "attest_method": "webauthn",
  "attest_aaguid": "00000000-0000-0000-0000-000000000000"
}
```

| Claim | Meaning |
|---|---|
| `acr` | Authentication Context Class Reference; `urn:quicbaas:auth:hardware-attested` on a hardware-attested login, otherwise absent |
| `amr` | Authentication Methods References: `webauthn`, `smartcard`, `mtls`, `hwk` (hardware key), `mfa` (multi-factor) |
| `attest_method` | `webauthn`, `tpm`, `xkey`, or `manual` |
| `attest_aaguid` | FIDO2 authenticator GUID (for WebAuthn only) |

### OIDC Discovery

QuicBaaS publishes authentication capabilities at standard discovery endpoints:

```bash
curl https://quicbaas.example.com/.well-known/openid-configuration
```

Key metadata:

```json
{
  "issuer": "https://quicbaas.example.com",
  "token_endpoint": "https://quicbaas.example.com/oauth2/token",
  "authorization_endpoint": "https://quicbaas.example.com/oauth2/authorize",
  "userinfo_endpoint": "https://quicbaas.example.com/oauth2/userinfo",
  "jwks_uri": "https://quicbaas.example.com/.well-known/jwks.json",
  "token_endpoint_auth_methods_supported": [
    "client_secret_basic",
    "client_secret_post",
    "tls_client_auth",
    "self_signed_tls_client_auth"
  ],
  "response_types_supported": [
    "code"
  ],
  "grant_types_supported": [
    "authorization_code",
    "refresh_token",
    "client_credentials"
  ]
}
```

**Deprecated (removed):** `password` and `implicit` grant types are no longer supported. OAuth 2.1 obsoletes them; QuicBaaS is passwordless-first.

### What's Removed

- **User Passwords**: No `password` field in user creation or login. All user authentication is WebAuthn or smartcard.
- **OAuth2 Password Grant**: The `password` grant type (RFC 6749 §4.3) is removed. Use `authorization_code` with PKCE instead.
- **OAuth2 Implicit Grant**: Removed per OAuth 2.1. Use `authorization_code` with PKCE.
- **Password login**: There is no password verb. Login is the
  unified factor ceremony `POST /api/v1/auth/login/begin` +
  `POST /api/v1/auth/login/finish` (mtls / fido2 / piv proof), or the
  tenant WebAuthn mount `/api/v1/iam/{tenant_id}/webauthn/login/{begin,finish}`.

### Configuration

The `iam:` keys (`pkg/config/config.go`, `pkg/config/iam_webauthn_config.go`):

```yaml
iam:
  webauthn:
    rp_id: "quicbaas.example.com"
    rp_display_name: "QuicBaaS"
    rp_origins:
      - "https://quicbaas.example.com"
    user_verification: "preferred"
    attestation_preference: "none"
    attestation_roots_file: ""
    timeout: "60s"
  aaguid:
    mode: enforce                 # enforce | log_only
    allowlist_file: /etc/quicbaas/aaguid-allowlist.json
  piv_login:
    enabled: false                # certs chain to security.tls_ca_file
    attestation_ca_file: ""       # vendor PIV attestation root
    allow_unattested: false
  mtls:                           # tls_client_auth trusts security.tls_ca_file
    tpm_ek_roots_file: ""
    xkey_roots_file: ""
```

The WebAuthn ceremony policy keys (`assurance`, `resident_key_requirement`,
`authenticator_attachment`) are listed in [engineering.md](engineering.md).

> **Defaults / derivation.** When `rp_id` and `rp_origins` are omitted they are
> derived from the canonical server issuer URL (the same value used for the
> OIDC issuer claim and the first-boot activation banner): `rp_id` becomes the
> issuer hostname and `rp_origins` becomes the issuer origin **including the
> port** (default scheme ports 443/80 are omitted to match the browser-sent
> `Origin` header). In the stock dev setup (`server.host: 127.0.0.1`, REST port
> 18080) this yields `rp_id: localhost` and `rp_origins: [https://localhost:18080]`
> — loopback IPs are canonicalised to `localhost` because a WebAuthn RP ID must
> be a domain, not an IP literal.
>
> **A node reached by IP address needs an explicit `rp_id`.** If `server.host`
> is a routable IP literal (an address such as `192.0.2.50`, or an IPv6
> address other than `::` / `::1`) and `iam.webauthn.rp_id` is not set,
> configuration validation refuses the configuration at load, before any
> listener starts, with an error on `iam.webauthn.rp_id`. A browser rejects
> an IP address as an RP ID, so the derived default could only fail at
> login. Set `rp_id` to the domain name clients use to reach the node, and
> `rp_origins` to its origin (for example `rp_id: pilot.example.lan`,
> `rp_origins: ["https://pilot.example.lan:18080"]`), or set `server.host`
> to a hostname. Explicit `rp_id` / `rp_origins` always win.

### Troubleshooting

| Issue | Cause | Solution |
|---|---|---|
| "Authenticator not allowed" | AAGUID is not in allowlist | Add the device AAGUID to the file named by `iam.aaguid.allowlist_file` |
| "Certificate verification failed" | mTLS client cert not enrolled | Pin the certificate with `quicbaas oauth2 client pin-cert <client-id> --cert-pem <file>` |
| "Token bound to wrong credential" | `cnf.x5t#S256` mismatch | Ensure client always presents the enrolled certificate; check cert renewal |
| "Challenge expired" | WebAuthn ceremony took >60s | Increase `iam.webauthn.timeout` or prompt user to retry |
| `auth login` returns bare `UNAUTHORIZED` at begin | Login sent no tenant scope; the per-tenant WebAuthn relying party fails closed | Pass `--tenant <id>` (defaults to `system`) |
| `auth login` returns `UNAUTHORIZED` at finish | No fido2 factor is enrolled for the credential in the qrdb auth-factor store | Enroll with `quicbaas auth factor add --type fido2` |
| `auth login --method mtls` returns `UNAUTHORIZED` at finish | The certificate is not enrolled as an mtls factor — it was never bound, or the binding predates the write-through | Re-run the binding (`auth.bootstrap_admin_piv_cert_path` on first boot, or the SO-cert init ceremony), or enroll explicitly with `quicbaas auth factor add --type mtls --cert <path>` |

### A downstream daemon's REST plane

A daemon built on go-quicbaas, such as go-trusted-platform's (go-trusted-platform#644), authenticates and authorises its REST plane through `sdk/go` and keeps no auth model, route guard or token format of its own. Its users log in to go-quicbaas (WebAuthn, PIV or mTLS) and present the platform access token that go-quicbaas issues. The daemon mounts the guard from `sdk/go/platformtoken` on each route:

```go
const issuer = "https://quicbaas.example.com"
v, _ := platformtoken.NewValidator(platformtoken.Options{
    Issuer: issuer,
    // A token from a WebAuthn, PIV or mTLS login carries the issuer as its aud.
    Audience:    issuer,
    JWKSURL:     issuer + "/.well-known/jwks.json",
    ReplayCache: dpop.NewMemoryReplayCache(nil),
    // The go-qrdb authorizer decides each permission route: RBAC, with
    // qrdbsdk.DecorateAuthorizer adding the ABAC policies. RBAC is that
    // undecorated RBAC, asked as well, so its SO deny-list holds even
    // when an ABAC policy allows.
    Authorizer: authz,
    RBAC:       rbacAuthz,
    // The default (hybrid) mode asks go-quicbaas whether the token is still
    // live. The introspection endpoint authenticates its caller: a registered
    // OAuth client's credentials, or a client certificate on the HTTP client.
    LivenessChecker: platformtoken.NewIntrospectionLivenessChecker(
        issuer+"/oauth2/introspect", nil).WithBasicAuth(clientID, clientSecret),
})
mux.Handle("GET /v1/keys", v.Middleware("keys:get")(keysHandler))

func keysHandler(w http.ResponseWriter, r *http.Request) {
    p, _ := platformtoken.FromContext(r.Context()) // p.TenantID, p.Subject, p.UserID
    ...
}
```

The guard reads the token from `Authorization: Bearer` or `Authorization: DPoP`. It verifies the signature against the issuer's JWKS and checks `iss`, `aud`, `exp` and the `at+jwt` type. It then verifies the DPoP proof of a DPoP-bound token against the request's method and URL and, through its ath claim, against the presented access token (RFC 9449 §4.3), requires the client certificate an mTLS-bound token names (`cnf` `x5t#S256`, RFC 8705, the binding a PIV or device-certificate login carries), and requires the route's permission among the token's granted scopes. It then runs the liveness check the validator's mode asks for, and last asks go-qrdb for the permission in the token's tenant: first `Options.RBAC`, go-qrdb's undecorated RBAC authorizer, then `Options.Authorizer`, that RBAC with its ABAC policies. Both see the token's complete principal: its subject, tenant, roles, scope and authentication claims (`auth_method`, `attest_method`, `attest_level`, `attest_aaguid`, `amr`, as `Identity.Metadata`). Admission needs both, so an ABAC policy that denies the request refuses it even when the scope was granted, and an ABAC allow cannot lift RBAC's SO deny-list for cryptographic operations or its tenant scope rules (in go-qrdb a matched ABAC allow never reaches the inner RBAC, which is why the guard asks RBAC directly). An ABAC condition on a claim's absence (`notexists`) or an `unless` exemption is judged on the claims the token carries. This holds for a token that carries no authentication claim at all, such as a `client_credentials` token. The guard always adds its own `auth_source` = `platform_token` mark to both `Identity.Metadata` and `Identity.Attributes` (the user-attribute namespace, `subject.user_attrs`), so go-qrdb never sees an empty attribute set, which it would treat as holding every attribute, and a condition on a missing user attribute is judged absent too. The token's scope bounds every grant: the guard refuses a permission outside it with 403 `insufficient_scope` before it asks the authorizer, so neither a role's store-resolved permissions nor a role-selected ABAC allow admits more than the token was issued for. The tenant and the user the daemon acts for are the token's; a tenant or user named in the request is never read. A refusal is 401 with a `Bearer` challenge (no or bad credential, or a binding not met), 403 `insufficient_scope` or `access_denied`, or 503 when the guard cannot decide (no JWKS, no liveness authority, or no authorizer or RBAC for a permission route). A router without net/http middleware calls `v.AuthorizeRequest(r, permission)` instead.

The permission check is the scope match in `platformtoken/authz.go`, a local matcher that SPEC departures D5 and D8 list for replacement by go-qrdb's permission matcher once it is re-exported. The guard makes that decision in one place, `AuthorizeRequest`, so the daemon's code does not change when the matcher does. Login through the SDK for a user of a tenant other than the system tenant is proven by slice `tenant-login-through-sdk` of [plans/2370.md](../plans/2370.md).

### References

- [FIDO2 / WebAuthn Spec](https://www.w3.org/TR/webauthn-2/)
- [NIST 800-63B](https://pages.nist.gov/800-63-3/sp800-63b.html) – Authenticator Assurance Level 3
- [RFC 6749](https://tools.ietf.org/html/rfc6749) – OAuth 2.0 Authorization Framework
- [OAuth 2.1 conformance](oauth21-conformance.md) – this server evaluated against draft-ietf-oauth-v2-1-16
- [RFC 8705](https://tools.ietf.org/html/rfc8705) – OAuth 2.0 Mutual-TLS Client Authentication
- [OIDC Core](https://openid.net/specs/openid-connect-core-1_0.html)
