### Changed

- **Every alpha tag publishes a complete pre-release (#3466).** The release
  run now pushes the server and CLI images under this repository's own
  package namespace, `<registry>/<owner>/<repo>/quicbaasd` and
  `<registry>/<owner>/<repo>/quicbaas` (lower-cased), which its token can
  write, in place of the old `jeremyhahn/quicbaasd` and `jeremyhahn/quicbaas`
  names. It also attaches the TypeScript SDK (`@quicbaas/sdk`) as
  `go-quicbaas-sdk-<ver>.tgz`, with its `.sha256` and its npm sha512 integrity
  string (`.integrity`); the tarball holds only `package.json` and the built
  `dist` output (`package.json` now has `"files": ["dist"]`), and
  `scripts/sdk-pack.sh` refuses to publish one that holds more or whose
  integrity string does not match it. The binary asset names are unchanged.
  Every action in `release.yml` is pinned by commit SHA, and `release.yml` is
  in the actionlint gate (`make actionlint`).
