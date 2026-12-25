# OAuth 2.1 / OIDC — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/oauth2-oidc/`.

## 1. Role

QuicBaaS is the identity broker of a platform. It owns the federation from a tenant
to its identity provider, issues one platform access token, and publishes the keys
that verify it. A downstream service is not an OIDC relying party: it validates one
token against one trust anchor with the SDK validator in
[`engineering.md`](engineering.md#4-reusable-sdk-validator--sdkgoplatformtoken).

| Component | Owns |
|---|---|
| go-qrdb | Tenants and their isolation, users, roles, permissions, the login ceremony, the barrier that protects stored keys |
| go-xkms | Signing keys, the certificate trust set, the WebAuthn and PIV verifiers |
| go-quicbaas | Federation, token issue and refresh, discovery and JWKS, OAuth clients, introspection, the dual-identity audit |
| Downstream service | Token validation, scope checks, row isolation by `tenant_id` |

## 2. Two settings per tenant

Isolation and identity source are independent. Every deployment model is a
combination of the two, and one server can host all combinations at once.

| Setting | Values |
|---|---|
| Isolation | `prefix`: shared barrier, own namespace. `barrier`: own root key and data key |
| Identity source | Local: QuicBaaS verifies the login factor. Federated: the tenant's own identity provider does |

The system tenant is for control only. It is not the source of defaults for other
tenants: a tenant setting that is empty falls back to the server configuration.

## 3. Client records belong to a tenant

The IAM store selects a tenant's data by the tenant in the operation's
**context**. The tenant inside a record's key is only a label. Two rules follow:

1. **A write uses the record's tenant, not the caller's.** `BackendStorage`
   binds the context to the application's `TenantID` (`appTenantContext`). The
   management surface has already decided whether the caller may name that tenant.
2. **The client id names its tenant without ambiguity.** `generateClientID` makes
   `app_<tenant>_<suffix>` with a base32 suffix, and `iam.TenantFromClientID`
   splits at the last separator. The base32 alphabet has no `_`, so the split is
   exact. Every token endpoint sets this tenant before it looks up the client.

If either rule is broken, a credential that was just issued is refused with
`401 invalid_client`, because the write and the read go to different namespaces.

### Agent enrollment is idempotent

`AppManager.RegisterAgentApp` derives the client id from the tenant and the
certificate Common Name (`iam.FleetNodeClientID`). An agent that enrolls again gets
the client it already has, with a new secret, because the stored secret is a digest
and cannot be returned. The client's grant is set to the scopes of this enrollment.
The certificate-bound client made with it is pinned again to the
certificate of this enrollment, so a renewed certificate keeps working on
`/oauth2/token-mtls`.

### Refusals can be diagnosed but not enumerated

The server log says which check refused a client: empty secret, unknown id, a
client record that does not decode, wrong secret, or an unusable stored digest
(`BackendStorage.warnClientAuthFailed`). It never contains a secret. The response
is one `invalid_client` for every reason. An empty secret is refused before the
client is looked up; every other refusal in this list performs one key
derivation, so neither the answer nor its timing shows whether a client exists.

## 4. Layers

| Layer | Mechanism | Owner |
|---|---|---|
| Boundary | Private ingress | Deployment, see [`engineering.md`](engineering.md#4-govcloud-private-ingress-sc-7) |
| Channel | mTLS; the client certificate is the service identity | go-qrdb and go-xkms |
| User identity | Platform access token | go-quicbaas |
| Sender constraint | DPoP (`cnf.jkt`) or certificate-bound token (`cnf.x5t#S256`) | go-quicbaas issues, the service verifies |
| Cryptography | Asymmetric keys only | go-xkms |
| Revocation and audit | Short lifetime, revocation, introspection, dual-identity audit | go-quicbaas |

## 5. The platform access token

The claims are listed in [`engineering.md`](engineering.md#1-token-contract).

**Signing.** The server signs with ES256. The signing key is created on first
start and kept by go-xkms in the replicated store, encrypted by the barrier. Its
`kid` is derived from the public key, so it does not change on a restart and is the same on every
node. A rotated key stays in the JWKS while tokens that it signed can still be
valid. If the key cannot be built, the server logs a warning and runs without the
OIDC provider; it never falls back to a temporary or symmetric key.

**One trust anchor.** The server has one issuer and one JWKS. The tenant is in
`tenant_id` and the authority is in `scp`; neither is in the signing identity. A tenant can have
its own signing key (`dedicated_signing_key` in its OIDC settings). That key has its
own `kid` in the same JWKS, under the same issuer. There is no issuer URL per tenant.

### Where `scp` comes from

`scp` holds permissions in the `resource:action` form of go-qrdb. It never comes
from what a client asked for.

- **A user** has roles. The issuer resolves `scp` from them
  (`TokenService.resolveEffectivePermissions`).
- **A service principal** (`client_credentials`) has no roles. Its authority is
  the grant on its application record (`Application.Scopes`). A request can narrow
  the grant. A permission outside the grant is refused with `invalid_scope`, and
  an application without a grant gets no permission.

A client's grant comes from a party that already holds the authority: agent
enrollment (`iam.FleetRuntimeGrant` through `AppManager.GrantScopes`), or a client
update by a caller who holds every scope that it grants. Registration does not
store scopes, because that would turn "register my client" into "grant my client
anything".

The OIDC scopes `openid`, `profile`, `email` and `offline_access` select claims.
They give no authority and never reach `scp`. The colon in a permission tells the
two kinds apart.

## 6. Federation

```mermaid
sequenceDiagram
    participant B as Browser
    participant Q as QuicBaaS
    participant P as Identity provider
    B->>Q: GET .../login
    Q->>Q: store state and nonce
    Q-->>B: redirect to the provider
    B->>P: sign in
    P-->>B: redirect with a code
    B->>Q: GET .../callback
    Q->>P: exchange the code
    Q->>Q: verify the ID token, map the claims
    Q-->>B: platform token
```

The provider's token never leaves the server. The platform token is always
QuicBaaS's own.

- **ID token.** The signature is verified against the provider's JWKS with an RSA
  or ECDSA algorithm. The issuer and the audience must match exactly, `exp` and
  `iat` must be present, and the nonce must equal the stored one. Any failure
  refuses the login. When the provider returns no ID token, the claims come from its
  user info endpoint.
- **Claim mapping.** A provider can map groups to roles and to scopes. When such a
  mapping exists and no group matches, the login is refused. Without a mapping the
  user gets the provider's default roles and scopes.
- **New users.** A user who has no link is created only when automatic provisioning
  is on.
- **Linking.** An external identity is linked to an existing user by email only when
  linking is on, the email is verified, and its domain is in the provider's list of allowed
  email domains.
- **Storage.** Providers, links and login state are in the tenant's own store and
  survive a restart.
- **Protocols.** OIDC and OAuth 2.0. There is no SAML or LDAP login flow.

`iam.OktaOnboarder` is a library helper that creates the Okta application, groups
and claims for a tenant. No server endpoint calls it.

## 7. Settings per tenant

| Tenant setting | Overrides |
|---|---|
| `rp_id`, `rp_display_name`, `rp_origins` | The WebAuthn relying party of the server |
| `dedicated_signing_key` | The shared signing key |

Each field is resolved on its own for each request. An empty field uses the
server's value.

## 8. Operator login and break-glass

Operators can log in through a provider that is registered in the system tenant.
This is an addition to local login, never a replacement.

- `iam.OperatorSSORegistrar` forces the provider into the system tenant, so an
  operator provider cannot land in a customer tenant by mistake.
- Registration is refused with `ErrBootstrapNotReady` until an administrator
  exists, and also when that check itself fails.
- Local login (mTLS, WebAuthn, PIV) goes through the go-qrdb login ceremony and never
  calls the federation manager. An outage of the identity provider therefore cannot lock
  administrators out.

## 9. Control mapping

| Control | Where it is met |
|---|---|
| SC-7 | Private ingress (deployment) |
| SC-8, SC-13 | mTLS; asymmetric keys held by go-xkms |
| IA-9 | Client certificate identity on the channel |
| IA-2 | WebAuthn or PIV at the server, or the federated provider |
| AC-3, AC-4 | `scp` for permissions, `tenant_id` for isolation |
| AC-12 | Short token lifetime, revocation, introspection |
| AU-2, AU-3 | Dual-identity audit events |
