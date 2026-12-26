### Fixed

- The Go SDK's `SessionClient.RevokeOthers` works over REST: the transport
  accepts the method and sends the session to keep, where the call used to
  end as unimplemented. A request without `keep_session_id` is refused
  before it is sent (#1657).
- The help of `quicbaas oauth2 client register --cert-thumbprint` names the
  form the server accepts, an unpadded base64url SHA-256 digest, and both
  mutual TLS methods the flag serves. It used to ask for a hex value, which
  the server refuses (#1657).
