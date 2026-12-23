### Security

- **The REST CA routes no longer mint service-kind SPIFFE identities
  (go-quicbaas#3108).** `POST /api/v1/xkms/ca/issue` and
  `POST /api/v1/xkms/ca/sign` need only `certs:generate`. With a SPIFFE trust
  domain configured, a request whose profile would stamp a service-kind
  (`svc`) SPIFFE ID, such as `server`, now gets 403 and the CA is not called,
  as the MCP CA tools already did. `client` leaves still issue.
