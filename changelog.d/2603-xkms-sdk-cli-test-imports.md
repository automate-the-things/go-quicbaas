### Changed

- Six more test files (the cmd/quicbaas CLI tests and the kms safety integration test) import go-xkms types through `go-xkms/sdk/go` instead of `go-xkms/pkg/types`, and `TestNoGoXKMSPkgImports` guards them (#2603).
