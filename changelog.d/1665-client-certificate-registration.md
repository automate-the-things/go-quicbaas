### Added

- **A client registers the certificates it authenticates with.** A
  `self_signed_tls_client_auth` client (RFC 8705) sends `jwks`, a JWK Set with
  its certificates, or `jwks_uri`, the HTTPS address where it publishes that
  set, at registration, at an update and at dynamic client registration, on
  every transport. The token endpoint accepts any certificate of the set. The
  set of an address is read when a client asks for a token and is held in
  memory for about a minute; an address in a reserved or internal network is
  refused. Before, such a client was refused at registration. (#1665)
- `quicbaas oauth2 client register` and `update` take `--jwks` and
  `--jwks-uri`, and `update` takes `--auth-method` and `--cert-pem`. (#1665)

### Changed

- The token endpoint refuses a `self_signed_tls_client_auth` certificate
  outside its validity period. (#1665)
- `quicbaas oauth2 client pin-cert` replaces all certificates of a
  `self_signed_tls_client_auth` client, takes `--jwks` and `--jwks-uri` too, and
  refuses a client with another method. `register` refuses a certificate flag
  that does not fit the method; before, it was ignored. (#1665)

### Breaking

- **Breaking:** `quicbaas oauth2 client register` and `pin-cert` no longer have
  the flag `--cert-thumbprint`. Migration: give the certificate itself with
  `--cert-pem`, or a set with `--jwks` or `--jwks-uri`. A client whose thumbprint
  was pinned earlier keeps working until its certificates are replaced. (#1665)
