### Removed

- The Go SDK's path-addressed DEK client: `Security().DEK()`,
  `quicbaas.NewDEKClient`, the package `sdk/go/client/dek` and its request
  and response types. No server route answered it any more. Use the
  per-tenant keyring, `Security().TenantDEK()` (#1653).

### Changed

- `quicbaas.DEKClient` now names go-qrdb's DEK service, the type
  `Security().TenantDEK()` returns. `quicbaas.QRDBDEKClient` stays as a
  second name for it (#1653).
