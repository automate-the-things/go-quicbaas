### Fixed

- **Generating MFA backup codes with the Go SDK over gRPC returns the codes
  (go-quicbaas#1657).** The call failed after the server had already replaced
  the old codes.
- **Data export and deletion requests over gRPC keep their format, categories
  and state (go-quicbaas#1657).** A completed export was shown as failed, a
  denied consent as expired, and the requested format and categories were
  dropped. A format the server does not support is now refused instead of
  answered with JSON.
