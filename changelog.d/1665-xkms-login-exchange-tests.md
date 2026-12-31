### Added

- The xkms login exchange is covered by integration tests on a composed
  node: PIV and passkey login return the OIDC provider's tokens, the access
  token's kid is in the JWKS, the bearer reaches its own tenant's REST route
  and is refused another tenant's, `/api/v1/auth/refresh` rotates the pair
  and refuses the spent refresh token, and `/api/v1/auth/logout` revokes
  both (#1665).
- A passkey login by a tenant user is tested end to end: its bearer reaches
  the user's own tenant and is refused another tenant's (#1665).
- The tenant-scoped passkey login finish,
  `POST /api/v1/iam/{tenant_id}/webauthn/login/finish`, issues the OIDC
  provider's tokens bound to the path's tenant and refuses another tenant's
  user; the public `/api/v1/webauthn/login/finish` still issues none to a
  tenant user (#1665).
