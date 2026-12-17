### Added

- A node's configuration gains a top-level `bootstrap` block: `bootstrap.seed`
  names the signed seed file and `bootstrap.seed_trust` pins the PEM public
  key its signature is to be checked against. This build does not apply a
  seed at first boot yet, so start-up refuses any configured `bootstrap.seed`
  rather than initialise a cluster without it; the refusal stays until the
  first-boot apply lands. The same check runs in `quicbaasd init`, before it
  creates the data dir or writes the init-done marker on any barrier
  strategy, and in server construction, so a host that loads a configuration
  and builds the server directly is refused too. Start-up also refuses a
  malformed block: an empty or blank `bootstrap.seed` (`seed: ""` and a bare
  `seed:` are refused, not read as "no seed"), a `bootstrap.seed` with no `bootstrap.seed_trust`, or a
  `seed_trust` that is not exactly one PEM `PUBLIC KEY` block, with nothing
  before it and no other block (even a broken one) beside it, holding one
  parseable public key. A configuration without a seed
  starts as before (#3523).
