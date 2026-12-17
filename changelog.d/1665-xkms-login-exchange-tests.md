### Added

- The xkms login exchange is covered by integration tests on a composed
  node: PIV and passkey login return the OIDC provider's tokens, the access
  token's kid is in the JWKS, the bearer reaches its own tenant's REST route
  and is refused another tenant's, `/api/v1/auth/refresh` rotates the pair
  and refuses the spent refresh token, and `/api/v1/auth/logout` revokes
  both (#1665).
