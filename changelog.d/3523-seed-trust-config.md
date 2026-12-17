### Added

- A node's configuration gains a top-level `bootstrap` block: `bootstrap.seed`
  names the signed seed file and `bootstrap.seed_trust` pins the PEM public
  key its signature is to be checked against. This build does not apply a
  seed at first boot yet, so start-up refuses any configured `bootstrap.seed`
  rather than initialise a cluster without it; the refusal stays until the
  first-boot apply lands. Start-up also refuses a malformed block: a blank
  `bootstrap.seed`, a `bootstrap.seed` with no `bootstrap.seed_trust`, or a
  `seed_trust` that is not exactly one PEM `PUBLIC KEY` block, with nothing
  before it and no other block (even a broken one) beside it, holding one
  parseable public key. A configuration without a seed
  starts as before (#3523).
