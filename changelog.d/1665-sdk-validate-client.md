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
  the same client ID, each keeps its own record and its place in the tenant's
  application list. A delete that names the tenant and cannot be completed
  answers an error, where it could answer success before; repeat it once the
  store is healthy. It never touches the application of another tenant. A
  delete by the client ID alone answers an error only while a repeat is sure to
  reach the same application. When only an entry of the deleted application may
  be left, it answers success and the server logs a warning that names the
  client ID and the tenant; the application no longer authenticates. Do not
  repeat such a delete by the client ID alone, which can belong to another
  tenant by then: repeat it with the tenant, which removes the entry. While a
  marker of the unfinished delete stands under the client ID, another tenant's
  registration of it answers a conflict.
- **An entry that a delete left does not stop the discard of a self-registered
  tenant (go-quicbaas#1665).** The discard took such an entry for an
  application and was refused. It is still refused when an application, or an
  entry whose application cannot be read, is there.
- **The secret of an application is stored once (go-quicbaas#1665).** The
  record of the tenant is the only place that holds an application. The entry
  under the client ID alone, which held a copy with the secret before, now only
  names the tenant. A rotation that fails leaves the old secret valid and no
  other, and a deleted application does not authenticate again. A copy that an
  older release wrote is not used for an application that has its record or
  that its tenant no longer lists, and is removed with the application. A
  registration that fails does not make such a copy valid again.
- **A registration that could not read whose a client ID is fails
  (go-quicbaas#1665).** It answered success before, with an application that
  the client ID alone did not find. It now leaves nothing; repeat it.
- **An edit of an application keeps a rotation that finished meanwhile
  (go-quicbaas#1665).** An update of the metadata could bring the old secret
  back before. An update, a rotation and a grant of scopes now apply to the
  application as it is stored, and answer a conflict when other writes keep
  changing it; repeat them then. An application that is stored only as the copy
  of an older release cannot be edited: the edit answers not found and changes
  nothing.
- **Deleting a tenant deletes its own applications only (go-quicbaas#1665).**
  An application of another tenant with the same client ID stays and still
  authenticates. A delete that the store could not complete answers its error;
  repeat it once the store is healthy. A conflict with other writes answers as
  a conflict, not as an internal error. When the store of that tenant cannot
  delete its applications safely or cannot be reached, the deletion is refused
  before a user, a key or a database of the tenant is removed. Upgrade every
  node before you delete a tenant: a node of an older release can write an
  application back while its tenant is being deleted.
- **A tenant's application list shows its own applications
  (go-quicbaas#1665).** This holds also when another tenant has an application
  with the same client ID.
- **The embedded client secret check uses the caller's whole identity
  (go-quicbaas#1665).** An embedded caller known by its verified identity is
  decided with its attributes, its scope permissions and, for a user, the roles
  it holds now, as over gRPC. A service token with `tenants:read` in its scope
  is served. An embedding program needs no code for this: the service of a
  running server decides. A service of the program's own that cannot decide
  about an identity refuses such a caller with the code `UNAVAILABLE`.
- **Only a denial reads as forbidden (go-quicbaas#1665).** When the permission
  of such a caller cannot be decided, the embedded client secret check answers
  `UNAVAILABLE`; a cancelled call and one that ran out of time keep the codes
  `CANCELED` and `TIMEOUT`. Each of them refuses the call.
- **A client secret check ends with its request (go-quicbaas#1665).** When the
  caller has gone before the secret is compared, the server does no key
  derivation for it.
