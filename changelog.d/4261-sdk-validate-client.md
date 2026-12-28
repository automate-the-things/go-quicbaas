### Added

- **The Go SDK checks an application's client ID and secret (go-quicbaas#4261).**
  `ValidateCredentials` on the application client answers `true` or `false` on
  the embedded, gRPC, Unix, REST, QUIC and MCP transports. A wrong secret, an
  unknown client and a client of another tenant get the same answer; a failure
  is an error and never "not valid". New are the gRPC call
  `IAMService/ValidateAppCredentials` and the MCP tool
  `quicbaas_iam_app_validate_credentials`; both need `tenants:read`, as the REST
  route does.

### Changed

- **`POST /api/v1/iam/validate-client` checks the client's tenant
  (go-quicbaas#4261).** A tenant's caller can check only its own clients:
  another tenant's client answers the same `401` as a wrong secret, where it
  answered `200` before. The body takes an optional `tenant_id`; naming a tenant
  the caller does not belong to answers `403`. The `401` for a pair that is
  not valid carries the error code `invalid_client`, which tells it from the
  `unauthorized` of a caller the server cannot authenticate. A check that could not be made,
  for example in a store outage, answers a server error and no longer `401`.
