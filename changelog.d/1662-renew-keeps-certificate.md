### Fixed

- `POST /api/v1/acme/renew`, on every transport, no longer revokes the existing certificate when it refuses to renew; `revoke` is accepted and not acted on, and `revoked` is always false (#1662).
