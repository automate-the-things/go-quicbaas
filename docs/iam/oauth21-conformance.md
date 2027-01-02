# IAM — OAuth 2.1 Conformance

> **Status: NORMATIVE** · Last verified: 2026-12-28
> The authorization server in `pkg/iam` and `pkg/api/rest`, compared with the pinned OAuth 2.1 draft.

This page compares the authorization server with
[draft-ietf-oauth-v2-1-18](../reference/draft-ietf-oauth-v2-1-18.txt) (11 December 2026), the
revision pinned in [docs/reference](../reference/README.md). Each row names the file and the
function or value that decides it.

Since revision -17 the header of the draft says that it obsoletes RFC 6749 and RFC 6750 once it is
approved. Until then both RFCs are in force, and comments in `pkg/iam` and `pkg/api/rest` still cite
them.

The server does not yet follow the draft in these points; the table gives the details:

- it issues a refresh token with every authorization code exchange, without a decision per client;
- a rotated refresh token starts a new lifetime, also for a browser-based application;
- it registers a redirect URI whose query holds a parameter of the authorization response;
- it does not check the redirect URIs of a client registered without the `authorization_code` grant;
- it sends no CORS header fields, which a browser-based application on another origin needs.

| Requirement | -18 section | Verdict | Code | Evidence |
|---|---|---|---|---|
| Implicit grant removed | §10, §10.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.Authorize`, `GetConfiguration` | Any `response_type` other than `code` returns `unsupported_response_type`, and discovery advertises only `SupportedResponseTypes()`. |
| Password grant removed | §10 | conforms | `pkg/iam/oidc.go` `OIDCProvider.Token`, `pkg/iam/oidc_app.go` | The token endpoint serves only `authorization_code`, `client_credentials` and `refresh_token` (the `grant_types_supported` list), and app registration and update refuse `password`. |
| PKCE required on the authorization code grant | §4.1.2.1, §4.1.3 | conforms | `pkg/iam/oidc.go` `OIDCProvider.Authorize`, `pkg/iam/oidc_types.go` `AuthCodeData.ValidatePKCE` | `Authorize` refuses a request without `code_challenge`, and it is the only path that issues a code. `ValidatePKCE` itself passes a code that has no challenge. |
| S256 only, `plain` refused and not advertised | §4.1.1, §7.5.2 | conforms | `pkg/iam/oidc.go` `CodeChallengeMethodS256`, `pkg/iam/oidc_types.go` `AuthCodeData.ValidatePKCE` | Any method other than S256 is refused at both endpoints, and `code_challenge_methods_supported` lists only `S256`. |
| `code_challenge_method` is REQUIRED | §4.1.1 | conforms | `pkg/iam/oidc.go` `ErrPKCEMethodRequired` | An authorization request without `code_challenge_method` is refused with `invalid_request`. |
| Exact string matching of redirect URIs | §2.3.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.validateAuthorizeClient`, `pkg/iam/oidc_redirect_uri.go` `redirectURIMatches` | The requested `redirect_uri` must equal a registered URI exactly, with no prefix or wildcard match. |
| Any port allowed for loopback redirect URIs | §2.3.1, §8.4.2 | conforms | `pkg/iam/oidc_redirect_uri.go` `redirectURIMatches` | The port is ignored for `http://127.0.0.1` and `http://[::1]` URIs only; every other URI matches exactly. |
| `redirect_uri` optional when one URI is registered | §4.1.1 | conforms | `pkg/iam/oidc.go` `resolveRedirectURI`, `ErrRedirectURIRequired` | When `redirect_uri` is omitted, the single registered URI is used. When the client registered none, or more than one, the request is refused directly with `ErrRedirectURIRequired`. |
| Redirect URI has no fragment | §2.3 | conforms | `pkg/iam/oidc_app.go` `validateRedirectURI`, `pkg/api/rest/iam_dynamic_registration.go` | Registration, app update and dynamic registration refuse a redirect URI that contains `#`. |
| Redirect URI query holds no authorization response parameter | §2.3 | does not conform | `pkg/iam/oidc_app.go` `validateRedirectURI`, `pkg/api/rest/iam_oidc.go` `redirectToClient` | Registration and app update do not look at the query, so a redirect URI with, for example, `state` or `error` in it is accepted. In the response a parameter that the server sets replaces the registered one of the same name; the others stay. |
| No `http` URL except a loopback redirect URI | §1.5, §8.4.2 | conforms in part | `pkg/iam/oidc_app.go` `validateRedirectURI`, `pkg/config/config.go` `SecurityConfig.TLSEnabled`, `pkg/server/iam_webauthn_config.go` `issuerURLFromConfig` | Registration for the `authorization_code` grant, and every app update that sends redirect URIs, accept `http` only for `127.0.0.1`, `[::1]` and `localhost`; the draft does not recommend `localhost`. A client registered without that grant stores its redirect URIs unchecked, and an update that adds the grant but sends no redirect URIs does not check them. TLS is always on for a network listener, so the issuer is an `https` URL. |
| Token request without `redirect_uri` | §4.1.3, §10.2 | conforms | `pkg/iam/oidc.go` `OIDCProvider.Token` | The code exchange compares `redirect_uri` only when the client sends it, against the URI the authorize step resolved. |
| Authorization code used once | §4.1.3 | conforms | `pkg/iam/oidc_tokens.go` `TokenService.ValidateAuthCode` | The code is deleted before tokens are issued. Earlier tokens are not revoked on reuse, which is a SHOULD. |
| Refresh tokens issued by a decision on risk and policy | §3.2.3 | does not conform | `pkg/iam/oidc.go` `OIDCProvider.generateTokenResponseForSession` | The draft says that the server MUST determine, from a risk assessment and its own policies, whether a client gets a refresh token. Every authorization code exchange returns one, also when the client is not registered for the `refresh_token` grant or did not ask for `offline_access`. A client without that grant cannot redeem it at the token endpoint. |
| Refresh tokens sender-constrained or rotated | §4.3.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.handleRefreshTokenGrant` | Every refresh revokes the presented token and issues a new one. Clients authenticate with `client_secret_basic`, `client_secret_post`, `tls_client_auth` or `self_signed_tls_client_auth` (`pkg/iam/oauth2_mtls.go`). |
| Rotation does not extend the refresh token of a browser-based application | §9.3.2 | does not conform | `pkg/iam/oidc.go` `OIDCProvider.handleRefreshTokenGrant`, `pkg/iam/oidc_session_refresh.go` `TokenService.issueRefreshCredential` | Each refresh token has a maximum lifetime (`auth.refresh_token_ttl`). The `refresh_token` grant gives the new token a full lifetime, counted from the refresh, not the rest of the first one. The server does not record whether a client is browser-based, so this holds for every client. |
| Access tokens limited to the token68 syntax | §1.4, §3.2.3 | conforms | `pkg/iam/oidc_tokens.go` `TokenService.GenerateAccessToken` | Every access token is a signed JWT: base64url parts joined by dots, which is within token68. |
| Refresh scope limited to the original grant | §4.3.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.handleRefreshTokenGrant` | A requested `scope` outside the original grant is refused with `invalid_scope`; scopes are compared as exact strings. |
| Client credentials not in the target URI | §2.4.1 | conforms | `pkg/api/rest/iam_oidc.go`, `pkg/api/rest/iam_oidc_introspect.go` | `client_id` and `client_secret` are read from HTTP Basic or the form body (`r.PostForm`), never from the URL query. |
| Bearer tokens never accepted in the query string | §5.1 | conforms | `pkg/api/rest/auth_support.go` `extractBearerToken`, `pkg/api/rest/iam_middleware.go` | Bearer tokens are read only from the `Authorization` header, and no handler reads `access_token` from the query. |
| CORS at the token endpoint, none at the authorization endpoint | §3.1, §3.2, §9.3 | conforms in part | `pkg/api/rest/server.go` `CORSOrigins` | The REST server adds CORS header fields only when `CORSOrigins` is set, and no configuration key sets it. The authorization endpoint therefore sends none, as the draft asks. The token endpoint sends none either, so a browser-based application on another origin cannot read its responses. |
| Token endpoint error codes | §3.2.4 | conforms | `pkg/iam/errors.go`, `pkg/api/rest/iam_errors.go` | The handlers return `invalid_request`, `invalid_client`, `invalid_grant`, `unauthorized_client`, `unsupported_grant_type` and `invalid_scope` from the -18 list. |
| 401 with `WWW-Authenticate` after a failed Basic authentication | §3.2.4 | conforms | `pkg/api/rest/iam_errors.go` `challengeBasicClient` | The 401 `invalid_client` response carries `WWW-Authenticate: Basic` when the client authenticated with Basic, on the token, revocation and introspection endpoints. |
| Authorization endpoint errors redirected to the client | §4.1.2.1 | conforms | `pkg/api/rest/iam_oidc.go` | Once the client and redirect URI are valid, errors are redirected to the client with `error`, `error_description`, `state` and `iss`; only client and redirect URI errors stay a direct 400. |
| `invalid_client` at the authorization endpoint | §4.1.2.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.validateAuthorizeClient`, `pkg/api/rest/iam_oidc.go` `respondAuthorizeError` | A `client_id` that cannot be read from the app store is answered with `invalid_client` in a direct 400, never a redirect, because no redirect URI is validated yet. The server has no state in which it refuses a known client as a whole, so it never sends `invalid_client` in a redirect. |
| No code for an end user outside the client's tenant | §4.1.2.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.Authorize`, `pkg/iam/errors.go` `AuthorizeTenantMismatchError` | Once the client, redirect URI and request are valid, an end user whose tenant is not the client's, or who has no tenant, is refused with `access_denied`, redirected to the client with the `state` and no code. The REST handler sets no end user until #1461 lands, so until then only callers that set one reach the check. |
