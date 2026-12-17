### Added

- A node's configuration gains a top-level `bootstrap` block: `bootstrap.seed`
  names the signed seed a new cluster starts from and `bootstrap.seed_trust`
  pins the PEM public key its signature is checked against. Start-up refuses
  a seed without a valid pinned key: a `bootstrap.seed` with no
  `bootstrap.seed_trust`, or a `seed_trust` that is not exactly one PEM
  `PUBLIC KEY` block holding one parseable public key, fails configuration
  validation and the node does not start (#3523).
