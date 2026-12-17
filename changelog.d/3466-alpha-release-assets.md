### Changed

- Every `v*-alpha*` tag publishes a complete GitHub pre-release in one run: the server and CLI binaries with their `.sha256`, the TypeScript SDK as `go-quicbaas-sdk-<ver>.tgz` (the `@quicbaas/sdk` package, built `dist` only) with its `.sha256` and npm sha512 `.integrity`, and the server and CLI images. The images now go under this repository's own package namespace, `<registry>/<owner>/<repo>/quicbaasd` and `.../quicbaas`, which the release token can write; the old `jeremyhahn/quicbaasd` and `jeremyhahn/quicbaas` pushes failed with `permission_denied` (#3466).
