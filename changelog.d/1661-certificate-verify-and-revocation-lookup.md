### Fixed

- **Certificate verify reports a valid client certificate as valid
  (go-quicbaas#1661).** The check required the server authentication usage,
  so a certificate issued with usage `client` was reported invalid.
- **Certificate verify returns an error when the CA cannot be asked
  (go-quicbaas#1661).** A failed revocation or CA certificate lookup was
  reported as an invalid certificate.
- **The Go SDK's `IsRevoked` reaches the server over REST
  (go-quicbaas#1661).** It called a route the server does not have, so every
  call failed.
