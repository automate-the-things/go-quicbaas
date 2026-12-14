### Changed

- Every `v*` tag's release run publishes the complete release with no manual
  step (#3466), and an alpha, beta or rc tag publishes it as a pre-release:
  - the server and CLI binaries with their `.sha256`, names unchanged;
  - the server, CLI and FIPS server images, now pushed under this
    repository's own package namespace,
    `ghcr.io/jeremyhahn/go-quicbaas/quicbaasd` and
    `ghcr.io/jeremyhahn/go-quicbaas/quicbaas`, which the release token can
    write;
  - the TypeScript SDK (`@quicbaas/sdk`) as `go-quicbaas-sdk-<ver>.tgz`,
    with `.sha256` and `.integrity` (its npm sha512 integrity string). The
    tarball holds only the built `dist` output.
