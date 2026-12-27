# IAM — OAuth 2.1 Conformance

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The authorization server in `pkg/iam` and `pkg/api/rest`, compared with the pinned OAuth 2.1 draft.

This page compares the authorization server with
[draft-ietf-oauth-v2-1-16](../reference/draft-ietf-oauth-v2-1-16.txt), the revision pinned in
[docs/reference](../reference/README.md). Each row names the file and the function or value that
decides it.

| Requirement | -16 section | Verdict | Code | Evidence |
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
| Token request without `redirect_uri` | §4.1.3, §10.2 | conforms | `pkg/iam/oidc.go` `OIDCProvider.Token` | The code exchange compares `redirect_uri` only when the client sends it, against the URI the authorize step resolved. |
| Authorization code used once | §4.1.3 | conforms | `pkg/iam/oidc_tokens.go` `TokenService.ValidateAuthCode` | The code is deleted before tokens are issued. Earlier tokens are not revoked on reuse, which is a SHOULD. |
| Refresh tokens sender-constrained or rotated | §4.3.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.handleRefreshTokenGrant` | Every refresh revokes the presented token and issues a new one. Clients authenticate with `client_secret_basic`, `client_secret_post`, `tls_client_auth` or `self_signed_tls_client_auth` (`pkg/iam/oauth2_mtls.go`). |
| Refresh scope limited to the original grant | §4.3.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.handleRefreshTokenGrant` | A requested `scope` outside the original grant is refused with `invalid_scope`; scopes are compared as exact strings. |
| Client credentials not in the request URI | §2.4.1 | conforms | `pkg/api/rest/iam_oidc.go`, `pkg/api/rest/iam_oidc_introspect.go` | `client_id` and `client_secret` are read from HTTP Basic or the form body (`r.PostForm`), never from the URL query. |
| Bearer tokens never accepted in the query string | §5.1 | conforms | `pkg/api/rest/auth_support.go` `extractBearerToken`, `pkg/api/rest/iam_middleware.go` | Bearer tokens are read only from the `Authorization` header, and no handler reads `access_token` from the query. |
| Token endpoint error codes | §3.2.4 | conforms | `pkg/iam/errors.go`, `pkg/api/rest/iam_errors.go` | The handlers return `invalid_request`, `invalid_client`, `invalid_grant`, `unauthorized_client`, `unsupported_grant_type` and `invalid_scope` from the -16 list. |
| 401 with `WWW-Authenticate` after a failed Basic authentication | §3.2.4 | conforms | `pkg/api/rest/iam_errors.go` `challengeBasicClient` | The 401 `invalid_client` response carries `WWW-Authenticate: Basic` when the client authenticated with Basic, on the token, revocation and introspection endpoints. |
| Authorization endpoint errors redirected to the client | §4.1.2.1 | conforms | `pkg/api/rest/iam_oidc.go` | Once the client and redirect URI are valid, errors are redirected to the client with `error`, `error_description`, `state` and `iss`; only client and redirect URI errors stay a direct 400. |
| No code for an end user outside the client's tenant | §4.1.2.1 | conforms | `pkg/iam/oidc.go` `OIDCProvider.Authorize`, `pkg/iam/errors.go` `AuthorizeTenantMismatchError` | Once the client, redirect URI and request are valid, an end user whose tenant is not the client's, or who has no tenant, is refused with `access_denied`, redirected to the client with the `state` and no code. The REST handler sets no end user until #1461 lands, so until then only callers that set one reach the check. |
