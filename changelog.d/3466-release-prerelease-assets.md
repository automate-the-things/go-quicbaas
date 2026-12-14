### Changed

- Every `v*-alpha*` tag publishes a GitHub pre-release with no manual step. The container images now live under the repository's own package namespace: `ghcr.io/<owner>/go-quicbaas/quicbaasd` and `ghcr.io/<owner>/go-quicbaas/quicbaas` (and `quicbaasd:<ver>-fips`), in place of `ghcr.io/<owner>/quicbaasd` and `ghcr.io/<owner>/quicbaas`. The binary asset names are unchanged (#3466).

### Added

- The release carries the TypeScript SDK (`@quicbaas/sdk`) as `go-quicbaas-sdk-<ver>.tgz`, with its `.sha256` and a `.integrity` asset holding the npm sha512 integrity string; the tarball holds only `package.json` and the built `dist` output (#3466).
