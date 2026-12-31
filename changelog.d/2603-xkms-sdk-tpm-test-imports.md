### Changed

- The TPM seal integration test and the tpmsim test import go-xkms through
  `go-xkms/sdk/go` instead of the go-xkms `pkg/` packages `tpm2`,
  `tpm2/store` and `types`, and `TestNoGoXKMSPkgImports` guards them (#2603).
