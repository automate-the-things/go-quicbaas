### Added

- **A client registers the certificates it authenticates with.** A
  `self_signed_tls_client_auth` client (RFC 8705) sends `jwks`, a JWK Set with
  its certificates, or `jwks_uri`, the HTTPS address where it publishes that
  set, at registration, at an update and at dynamic client registration, on
  every transport. The token endpoint accepts any certificate of the set. The
  set of an address is read when a client asks for a token and is held in
  memory for about a minute; an address in a reserved or internal network is
  refused. Before, such a client was refused at registration. Limit: the TLS
  handshake comes first, so the listener must trust the certificate, or its
  issuer, as a client CA before the token endpoint sees it; a certificate that
  no trusted CA signed is refused at the handshake. (#1665)
- `quicbaas oauth2 client register` and `update` take `--jwks` and
  `--jwks-uri`, and `update` takes `--auth-method` and `--cert-pem`. (#1665)

### Changed

- The token endpoint refuses a `self_signed_tls_client_auth` certificate
  outside its validity period. (#1665)
- `quicbaas oauth2 client pin-cert` replaces all certificates of a
  `self_signed_tls_client_auth` client, takes `--jwks` and `--jwks-uri` too, and
  refuses a client with another method. `register` refuses a certificate flag
  that does not fit the method; before, it was ignored. (#1665)
- A `tls_client_auth` or `self_signed_tls_client_auth` client gets no client
  secret at registration, and a secret is refused from it on every grant, at
  introspection and at revocation. A record that stores no method keeps its
  secret. (#1665)
- A `tls_client_auth` or `self_signed_tls_client_auth` client gets only the grant
  `client_credentials` by default, and any other grant is refused. (#1665)
- A dynamic client registration `PUT` replaces the client's certificates: a
  `jwks` or `jwks_uri` that the body leaves out is removed, and a
  `self_signed_tls_client_auth` body with neither is refused. (#1665)
- The server reads a `jwks_uri` over TLS 1.3 only. (#1665)
- A change of a client's certificates is refused when its audit event cannot be
  recorded. The event keeps the scheme, host and path of a `jwks_uri` and a
  digest of the whole address, never its query. Two concurrent updates of one
  client no longer overwrite each other; after a few conflicts an update is
  refused with a conflict error. (#1665)
- The MCP tool `quicbaas_iam_app_update` takes `tenants:create` for a change of
  the auth method or the certificates of a client, as REST and gRPC do; before,
  `tenants:update` was enough. (#1665)
- A client registered with a certificate can no longer switch itself to
  `client_secret_basic` or `client_secret_post` with its dynamic client
  registration `PUT`, which would have locked it out: the change is refused with
  `invalid_client_metadata`. A lost concurrent update of that `PUT` answers
  `409`. (#1665)

### Breaking

- **Breaking:** `quicbaas oauth2 client register` and `pin-cert` no longer have
  the flag `--cert-thumbprint`. Migration: give the certificate itself with
  `--cert-pem`, or a set with `--jwks` or `--jwks-uri`. A client whose thumbprint
  was pinned earlier keeps working until its certificates are replaced. (#1665)
