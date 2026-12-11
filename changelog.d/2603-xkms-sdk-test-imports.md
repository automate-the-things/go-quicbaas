### Changed

- Fifteen test files now import go-xkms through `go-xkms/sdk/go` (its root
  package, `transport` and `webauthnclient`) instead of the go-xkms `pkg/`
  packages `types`, `tpm2`, `storage`, `xkms`, `api/transport` and
  `webauthn/client`, and `TestNoGoXKMSPkgImports` guards them (#2603).
