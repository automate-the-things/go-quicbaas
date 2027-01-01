### Added

- **The reverse-proxy engine chooses the certificate by the server name of the
  handshake** (#4334). `Deps.Certificates` takes a source that returns the
  certificate of a host with a `crypto.Signer`, so the private key can stay in
  a key service. A name no route serves is refused in the handshake.
  A request for another host than its handshake named is answered 421.
  `Engine.SetCertificates` replaces the source without a restart. Disabling a
  key stops new connections to its host only.

### Changed

- **The reverse-proxy engine serves TLS 1.3 only** (#4334). A `ServerTLS`
  whose highest version is below TLS 1.3 is refused with
  `ErrTLSVersionTooLow`, and a client without TLS 1.3 completes no handshake.
