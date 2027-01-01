### Added

- **The Go SDK checks an application's client ID and secret (go-quicbaas#1665).**
  `ValidateCredentials` on the application client answers `true` or `false` on
  the embedded, gRPC, Unix, REST, QUIC and MCP transports. A wrong secret, an
  unknown client and a client of another tenant get the same answer; a failure
  is an error and never "not valid". New are the gRPC call
  `IAMService/ValidateAppCredentials` and the MCP tool
  `quicbaas_iam_app_validate_credentials`; both need `tenants:read`, as the REST
  route does.

### Changed — BREAKING: `POST /api/v1/iam/validate-client` checks the client's tenant

- **A client of another tenant is not valid (go-quicbaas#1665).** A tenant's
  caller can check only its own clients: another tenant's client, presented with
  its own right secret, answers the same `401` as a wrong secret, where it
  answered `200` `{"valid": true}` before. A wrong secret and an unknown client
  answered `401` before and still do. The body takes an optional `tenant_id`;
  naming a tenant the caller does not belong to answers `403`.
- **A caller of the system tenant names the tenant it checks
  (go-quicbaas#1665).** Without a `tenant_id` it checks the clients of the
  system tenant only; a client of another tenant answers `401`, where it
  answered `200` before. To check one, send its tenant in `tenant_id`; the
  caller needs `tenants:read` in that tenant.
- **A check that could not be made is a server error (go-quicbaas#1665).** A
  store outage or a failed key derivation, for example, answers `5xx`, where it
  answered the `401` of a pair that is not valid before. The OAuth2 token
  endpoint answers a failed key derivation with `server_error`, not
  `invalid_client`.
- **The refusal carries the error code `invalid_client` (go-quicbaas#1665).**
  The `401` for a pair that is not valid carried `unauthorized`, the code of a
  caller the server cannot authenticate; it now carries `invalid_client`, so a
  client tells the two apart by the code. The description stays
  `invalid client credentials`.

### Fixed

- **Deleting, updating or rotating the secret of an application changes one
  tenant only (go-quicbaas#1665).** When two tenants have an application with
  the same client ID, each keeps its own record, its place in the tenant's
  application list and its record from an older release. A delete that cannot
  be completed answers an error, where it could answer success before; repeat
  it once the store is healthy. An update or a registration is refused with the
  store's error when the older record cannot be read.
- **The embedded client secret check uses the caller's whole identity
  (go-quicbaas#1665).** An embedded caller known by its verified identity is
  decided with its attributes, its scope permissions and, for a user, the roles
  it holds now, as over gRPC. A service token with `tenants:read` in its scope
  is served. A host whose policy engine has an authorizer of its own implements
  `iam.IdentityAuthorizer` on it; without that, such a caller is refused.
- **A client secret check ends with its request (go-quicbaas#1665).** When the
  caller has gone before the secret is compared, the server does no key
  derivation for it.
