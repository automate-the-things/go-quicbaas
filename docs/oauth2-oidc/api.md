# OAuth 2.1 / OIDC — API

> **Status: NORMATIVE** · Last verified: 2026-12-29
> Endpoints, transports, permissions, configuration and errors. Feature folder: `docs/oauth2-oidc/`.

QuicBaaS is an OAuth 2.1 authorization server and OpenID Connect provider, and
it can delegate login to an external identity provider. The IAM side (users,
roles, sessions) is in [`../iam/api.md`](../iam/api.md).

## Protocol endpoints

These paths are part of the OAuth and OIDC protocols, so they are served over
HTTP (REST and HTTP/3) only. "Client" means that the client authenticates in the
request; no QuicBaaS permission applies.

| Endpoint | Purpose | Caller |
|---|---|---|
| `GET /.well-known/openid-configuration` | OIDC discovery | public |
| `GET /.well-known/oauth-authorization-server` | Authorization server metadata (RFC 8414) | public |
| `GET /.well-known/oauth-protected-resource` | Protected resource metadata for MCP (RFC 9728) | public; `404` until enabled |
| `GET /.well-known/jwks.json` | Public signing keys, every active `kid` | public |
| `GET /oauth2/authorize` | Start an authorization-code flow | public |
| `POST /oauth2/token` | Issue or refresh tokens | client |
| `POST /oauth2/token-mtls` | Certificate-bound token (RFC 8705), `client_credentials` only | client certificate |
| `POST /oauth2/revoke` | Revoke a token (RFC 7009) | client |
| `POST /oauth2/introspect` | Introspect a token (RFC 7662) | client certificate or client |
| `GET /oauth2/userinfo` | Claims of the token's user | access token |
| `POST /oauth2/register/` | Dynamic client registration (RFC 7591) | `tenants:create`, or anonymous when configured |
| `GET`, `PUT`, `DELETE /oauth2/register/{client_id}` | Manage a registration (RFC 7592) | registration access token |

`token`, `revoke` and `introspect` share one per-source rate limiter.

## Management capabilities

Each row is one capability. `MISSING` means that the transport does not serve it.
Paths under `/api/v1/tenants/{tenant_id}` are written `…/`. `IAM()` is
`Identity().IAM()` on the SDK client.

| Capability | REST and QUIC (HTTP/3) | gRPC and Unix socket | MCP tool | SDK, every form including embedded | Permission |
|---|---|---|---|---|---|
| Register a client | `POST …/apps/` | `IAMService/RegisterApp` | `quicbaas_iam_app_register` | `IAM().App().Register` | `tenants:create` |
| Read a client | `GET …/apps/{client_id}` | `IAMService/GetApp` | `quicbaas_iam_app_get` | `IAM().App().Get` | `tenants:read` |
| List clients | `GET …/apps/` | `IAMService/ListApps` | `quicbaas_iam_app_list` | `IAM().App().List` | `tenants:read`; MCP `tenants:list` |
| Update a client | `PUT …/apps/{client_id}` | `IAMService/UpdateApp` | `quicbaas_iam_app_update` | `IAM().App().Update` | `tenants:create` |
| Rotate a client secret | `POST …/apps/{client_id}/rotate-secret` | `IAMService/RotateAppSecret` | `quicbaas_iam_app_rotate_secret` | `IAM().App().RotateSecret` | `tenants:create` |
| Check a client ID and secret | `POST /api/v1/iam/validate-client` | `IAMService/ValidateClient` | `quicbaas_iam_app_validate_client` | `IAM().App().ValidateClient` | `tenants:read` |
| Delete a client | `DELETE …/apps/{client_id}` | `IAMService/DeleteApp` | `quicbaas_iam_app_delete` | `IAM().App().Delete` | `tenants:delete` |
| Create a provider | `POST …/providers/` | `FederationService/CreateProvider` | `MISSING` | `IAM().CreateProvider` | `tenants:create` |
| Read a provider | `GET …/providers/{provider_id}` | `FederationService/GetProvider` | `quicbaas_iam_federation_getprovider` | `IAM().GetProvider` | `tenants:read` |
| List providers | `GET …/providers/` | `FederationService/ListProviders` | `quicbaas_iam_federation_listproviders` | `IAM().ListProviders` | `tenants:read` |
| Update a provider | `PUT …/providers/{provider_id}` | `FederationService/UpdateProvider` | `MISSING` | `IAM().UpdateProvider` | `tenants:create` |
| Delete a provider | `DELETE …/providers/{provider_id}` | `FederationService/DeleteProvider` | `quicbaas_iam_federation_deleteprovider` | `IAM().DeleteProvider` | `tenants:delete` |
| Link an identity | `POST …/users/{user_id}/links/` | `FederationService/LinkAccount` | `quicbaas_iam_federation_linkaccount` | `IAM().LinkIdentity` | `tenants:create` |
| List linked identities | `GET …/users/{user_id}/links/` | `FederationService/GetUserLinks` | `quicbaas_iam_federation_getuserlinks` | `IAM().ListUserIdentities` | `users:read` |
| Unlink an identity | `DELETE …/users/{user_id}/links/{provider_id}` | `FederationService/UnlinkAccount` | `quicbaas_iam_federation_unlinkaccount` | `IAM().UnlinkIdentity` | `users:update`; gRPC `tenants:delete` |
| Start a federated login | `GET /api/v1/auth/providers/{tenant_id}/{provider_name}/login` | `FederationService/BeginFederatedLogin` | `MISSING` | see the next table | public |
| Finish a federated login | `GET /api/v1/auth/providers/{tenant_id}/{provider_name}/callback` | `FederationService/HandleFederatedCallback` | `MISSING` | see the next table | public |

On gRPC, a provider request that sets automatic provisioning, account linking or
default roles also needs `roles:assign`, and account linking also needs
`federation_linking:manage`. The REST provider body has no field for these
settings. On REST and gRPC, deleting a provider that provisions, links or has linked
accounts also needs `roles:assign`, and so does an update that points a provider
which grants roles or has linked accounts at another identity source. The allowed email domains that linking requires can be set only in the
embedded form.

The check answers for clients of the caller's own tenant; the system tenant may
check any client. A wrong secret, an unknown client, a disabled client and another
tenant's client get one refusal: `401` with `invalid client credentials` on REST
and QUIC, `valid: false` on gRPC, Unix and MCP, and `false` with no error from the
SDK on every transport. A check that could not be made, for example because
storage is down, is an error and never a refusal.

Updating a client with `enabled: false` disables it, and `enabled: true` enables
it again; an update that omits the field leaves it as it is. A disabled client is
refused at `/oauth2/authorize`, at the token endpoints and by the check above.
Access tokens issued before stay valid until they expire.

An authenticated MCP client does not see a tool marked `MISSING`: the server
hides and refuses a tool that has no permission mapping.

### Token and login calls in the SDK

`Security().Auth()` has the same methods on every transport. A method that the
transport does not serve returns an unimplemented error.

| SDK method | REST and QUIC | gRPC and Unix socket | MCP | Embedded |
|---|---|---|---|---|
| `BeginLogin`, `FinishLogin` | yes | yes | yes | yes |
| `Logout`, `IntrospectToken` | yes | yes | yes | yes |
| `RefreshToken`, `ValidateToken` | yes | yes | `MISSING` | yes |
| `BeginFederatedLogin`, `HandleFederatedCallback` | `MISSING` | yes | `MISSING` | yes |
| `ListProviders`, `GetProvider` | `MISSING` | yes | `MISSING` | yes |
| `GetSession`, `ListSessions`, `RevokeSession`, `RevokeAllSessions` | `MISSING` | yes | yes | yes |
| `GetJWKS`, `GetOpenIDConfiguration` | `MISSING` | `MISSING` | `MISSING` | yes |

For the capabilities marked `MISSING` on REST, call the HTTP endpoint directly.
Session management is in [`../iam/api.md`](../iam/api.md). `Login`, the password
form, is always refused: QuicBaaS has no password login.

## Client registration

A management registration carries `name`, `redirect_uris`, `resource_prefix`,
`grant_types`, `response_types`, `token_endpoint_auth_method`, and `jwks` or
`jwks_uri`. The response returns the `client_secret` once; the server keeps only a digest of it.
A client registered with `tls_client_auth` or `self_signed_tls_client_auth` gets no
secret, and the server refuses a secret from it on every grant, at introspection and at
revocation. A record from before the method was stored keeps its secret.
Such a client gets the grant `client_credentials` by default and may use no other grant: a
registration, or an update that sets the method or the grant types, with another grant is refused.

- A client id has the form `app_<tenant>_<suffix>`.
- Grant types are `authorization_code`, `client_credentials`, `refresh_token`
  and `urn:ietf:params:oauth:grant-type:device_code`. The token endpoint serves
  the first three. `implicit` and `password` are refused.
- The response type is `code`.
- A redirect URI is HTTPS, or HTTP on a loopback host, without a fragment. REST
  asks for at least one redirect URI for every client; gRPC asks for one only when the
  client uses `authorization_code`.
- Registration does not grant scopes.

An update can change `name`, `redirect_uris`, `grant_types`, `response_types`,
`resource_prefix`, `scopes`, `token_endpoint_auth_method`, `jwks`, `jwks_uri` and
`mtls_cert_thumbprint`; REST also takes `default_audience`. A caller can grant only scopes
that it holds itself; one scope outside that set refuses the whole update. A field
that the server cannot store is refused, not ignored.

Deleting a client stops it from getting new tokens. It does not revoke the tokens
it already has.

### Client certificates

**Limit: the listener must trust the certificate.** The TLS handshake comes before
the token endpoint. A listener closes a connection whose client certificate does not
chain to one of its trusted client CAs, so the certificate that a client registers, or
its issuer, must be among those CAs. Otherwise the token endpoint never sees it. A
certificate that a client makes itself and that no trusted CA signed is refused at the
handshake.

A `self_signed_tls_client_auth` client (RFC 8705, section 2.2) registers the
certificates that it authenticates with. It sends one of two members, never both, and
a client with another method can send neither:

- `jwks` is a JWK Set, as a string of JSON. Each key carries its certificate in
  `x5c`.
- `jwks_uri` is an HTTPS address where the client publishes such a set. The server
  refuses an address that resolves to a reserved or internal network. It keeps the set in
  memory for about a minute and does not store it, so a client changes its
  certificates without a call to QuicBaaS.

An update with `jwks` or `jwks_uri` replaces the client's certificates; a change to
another method removes them. `mtls_cert_thumbprint`, the unpadded base64url SHA-256 of
one certificate, is the earlier form. It works for a client that has no set and no
address, and is refused for any other, including an update that clears the set or the
address in the same request. The server writes each change of a client's certificates
to the audit log before it stores the change. If the audit log cannot record it, the
change is refused. The event names the changed field, and of an address it keeps only
the scheme, host and path, plus a SHA-256 digest of the whole address. An update that
races another update of the same client is applied again to the newer record. After a
few such conflicts it is refused with a conflict error.

## Dynamic client registration

`POST /oauth2/register/` is off by default and answers `403 access_denied` until
`iam.dynamic_client_registration.enabled` is `true`. The caller presents an
initial access token whose user holds `tenants:create`; the client belongs to
that token's tenant. To let a client register without a token, set
`iam.dynamic_client_registration.anonymous_tenant_id` to the tenant that receives
such clients. It must not be the system tenant.

```bash
curl -X POST https://quicbaas.example.com/oauth2/register/ \
  -H "Authorization: Bearer $INITIAL_ACCESS_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "client_name": "Example client",
    "redirect_uris": ["http://127.0.0.1/callback"],
    "grant_types": ["authorization_code", "refresh_token"],
    "response_types": ["code"],
    "token_endpoint_auth_method": "client_secret_basic"
  }'
```

The `201` response has `client_id`, `client_secret`, `client_id_issued_at`,
`client_secret_expires_at` (`0`: it does not expire), `registration_access_token`
and `registration_client_uri`. Keep the registration access token: it is the only
credential for reading, changing or deleting the registration.

The body also takes `jwks`, here as a JSON object, or `jwks_uri`: see
[client certificates](#client-certificates). The listener must trust the client's
certificate, or its issuer, before the token endpoint sees it. A `PUT` to the
registration client URI replaces the registration: a `jwks` or `jwks_uri` that the
body leaves out is removed, and a `self_signed_tls_client_auth` body with neither is
refused with `invalid_client_metadata`. A client registered with a certificate holds
no secret, so its own `PUT` to `client_secret_basic` or `client_secret_post` is
refused with `invalid_client_metadata` and changes nothing; an administrator can
change the method and then rotate the secret. The management API keeps partial updates.

A requested `scope` is returned in the response but is not granted. The errors are
`invalid_redirect_uri`, `invalid_client_metadata`, `invalid_token` and
`access_denied`.

## Authorization endpoint

**Known gap.** `/oauth2/authorize` does not authenticate the user. It issues a
code that is not tied to a user, so exchanging that code fails with `server_error`.
Use `client_credentials`, or the login ceremony in
[`../iam/api.md`](../iam/api.md), until this is built.

| Parameter | Rule |
|---|---|
| `response_type` | `code` |
| `client_id` | required |
| `redirect_uri` | must match a registered URI; may be left out when exactly one is registered |
| `code_challenge` | required |
| `code_challenge_method` | `S256`; `plain` is refused |
| `scope`, `state`, `nonce` | optional |
| `resource` | optional resource indicator (RFC 8707); becomes the token's audience |

A redirect URI matches exactly. A registered `http` URI on `127.0.0.1` or `[::1]`
also matches on any port; `localhost` does not. An error in the client or the
redirect URI answers `400` directly. Every other error is a redirect that carries
`error`, `state` and `iss` (RFC 9207).

## Token endpoint

The body is form-encoded. A client authenticates with HTTP Basic or with
`client_id` and `client_secret` in the body, never in the query string.

```bash
curl -X POST https://quicbaas.example.com/oauth2/token \
  -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=client_credentials \
  -d scope=projects:read
```

| Grant | Parameters | Behavior |
|---|---|---|
| `authorization_code` | `code`, `code_verifier`, optional `redirect_uri`, `resource` | `redirect_uri` and `resource`, when sent, must equal those of the authorization request |
| `client_credentials` | optional `scope`, `resource` | scopes come from the client's own grant; the whole grant when `scope` is left out; no refresh token |
| `refresh_token` | `refresh_token`, optional `scope` | returns a new refresh token and consumes the old one; `scope` can only narrow |

The response has `access_token`, `token_type`, `expires_in` and `scope`, and where
the grant provides them `refresh_token` and `id_token`. A request with a valid
`DPoP` header gets a token bound to that key and `token_type: DPoP`; without the
header the type is `Bearer`.

`POST /oauth2/token-mtls` authenticates the client by its certificate and binds
the token to it through `cnf.x5t#S256`. A `self_signed_tls_client_auth` client
presents one of its registered certificates, within the validity period of the
certificate. The server's listener closes a connection whose client certificate does
not chain to one of its trusted client CAs, so the certificate, or its issuer, must be
among them. The tenant comes from the tenant's SPIFFE ID in the certificate, or from the
home realm of the host name, and must be the client's tenant.

## Revocation, introspection and user info

- **Revoke** takes `token` and accepts an access token or a refresh token. An unknown token
  is a success, as RFC 7009 requires. A client cannot revoke a token issued to
  another client.
- **Introspect** is described in
  [`engineering.md`](engineering.md#1-introspection-endpoint-rfc-7662).
- **User info** takes the access token in the `Authorization: Bearer` header.

## Discovery

The two metadata documents advertise the grants `authorization_code`,
`client_credentials` and `refresh_token`; the client authentication methods
`client_secret_basic`, `client_secret_post`, `tls_client_auth` and
`self_signed_tls_client_auth`; PKCE `S256`; certificate-bound access tokens; and
the `iss` response parameter.

`/.well-known/oauth-protected-resource` describes the MCP endpoint as a protected
resource. It lists the resource URI, the authorization servers and the supported
scopes. The `mcp:*` scopes in that list are advertised only: access to an MCP tool is
decided by its permission, see
[`../authorization/api.md`](../authorization/api.md).

## Federated login

The browser starts at the `login` path with a `redirect_uri` parameter, signs in
at the provider, and returns to the `callback` path. Register this callback at the
provider:

```text
https://quicbaas.example.com/api/v1/auth/providers/{tenant_id}/{provider_name}/callback
```

Use `_` or `auto` as a path segment to let the server choose. It finds the tenant
from the `X-Tenant` header, the host name or the email domain in `login_hint`. It
chooses the provider when the tenant has exactly one enabled provider, and refuses
otherwise.

A provider needs `name`, `type` and `client_id`, and an issuer URL for type `oidc`.
The issuer is `issuer` in the REST body and `issuer_url` in the SDK. The type values
`saml` and `ldap` are accepted, but no login flow exists for them.

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `auth.access_token_ttl` | `15m` | Access token lifetime, from 1 to 60 minutes |
| `auth.refresh_token_ttl` | 7 days | Refresh token lifetime |
| `auth.id_token_ttl` | `1h` | ID token lifetime |
| `auth.auth_code_ttl` | `10m` | Authorization code lifetime |
| `iam.dynamic_client_registration.enabled` | `false` | Serve dynamic registration |
| `iam.dynamic_client_registration.anonymous_tenant_id` | empty | Tenant for registrations without a token |
| `server.mcp.authorization.enabled` | `false` | Serve the protected resource metadata |
| `server.mcp.authorization.resource_uri` | | The MCP resource identifier |
| `server.mcp.authorization.authorization_servers` | | Issuers that the metadata names |
| `server.mcp.authorization.resource_documentation` | | Documentation URL in the metadata |

Clients, providers and signing keys are records in the store, not configuration.

## Errors

OAuth endpoints answer with `error` and `error_description`.

| Error | Cause |
|---|---|
| `invalid_request` | A parameter is missing or malformed |
| `invalid_client` | Client authentication failed. The answer is the same for every reason |
| `invalid_grant` | The code or refresh token is expired, used, revoked or issued to another client, or `resource` differs |
| `unauthorized_client` | The client may not use this grant |
| `unsupported_grant_type` | The endpoint does not serve this grant |
| `unsupported_response_type` | Not `code` |
| `invalid_scope` | A permission scope (one with a `:`) is outside the grant |
| `invalid_dpop_proof` | The DPoP proof did not verify |
| `access_denied` | The request is refused |
| `server_error`, `temporarily_unavailable` | The server could not complete the request |
