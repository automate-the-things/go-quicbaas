### Security

- The OIDC provider's authorization step no longer issues a code to an end user for a client registered in another tenant. Once the client and redirect URI are validated, the refusal is redirected to the client as `access_denied` with the `state` and no code (RFC 6749 §4.1.2.1); an end user with no tenant is refused too (#1922). The HTTP `/oauth2/authorize` route does not yet pass the caller's identity to the provider, so the check applies only once that route resolves its end user (#1665).
