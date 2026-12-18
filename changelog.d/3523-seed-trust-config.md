### Added

- A node's configuration gains a top-level `bootstrap` block: `bootstrap.seed`
  names the signed seed file and `bootstrap.seed_trust` pins the PEM public
  key its signature is to be checked against. This build does not apply a
  seed at first boot yet, so start-up refuses any configured `bootstrap.seed`
  rather than initialise a cluster without it; the refusal stays until the
  first-boot apply lands. `quicbaasd start` refuses before it creates the data
  or socket directory or probes storage. The same check runs in `quicbaasd
  init`, before it creates the data dir or writes the init-done marker on any
  barrier strategy, and in server construction and start, so a host that
  loads a configuration and builds the server directly, or sets a seed after
  construction, is refused too. Start-up also refuses a malformed block: an
  empty or blank `bootstrap.seed` (`seed: ""` and a bare `seed:` are refused,
  not read as "no seed"), a `bootstrap.seed` with no `bootstrap.seed_trust`,
  or a supplied `seed_trust` (a blank or bare one included) that is not
  exactly one PEM `PUBLIC KEY` block, with nothing before it and no other
  block (even a broken one) beside it, holding one parseable public key. A
  configuration without a seed starts as before (#3523). Both keys can also
  be set as `QUICBAAS_BOOTSTRAP_SEED` and `QUICBAAS_BOOTSTRAP_SEED_TRUST`,
  and a bare key in the file is refused even when a host sets the other key
  as an override (#3742).

### Fixed

- A configuration file found by its default name (no `--config` path) that
  fails to read or parse is now an error, in `quicbaasd` and in the config
  loader, instead of being skipped for defaults (#3739).
- A reused configuration `Validator` reports the configuration it is given:
  errors from an earlier call no longer stop the later sections from being
  checked or reach the next result (#3742).
- `devcluster` node config files keep the base configuration's `bootstrap`
  block, so a node started from a generated file is refused as the node
  configuration in memory is (#3748).
- A bare `bootstrap.seed` or `bootstrap.seed_trust` key in the file is
  refused as blank even when an embedding host sets a default for it, and a
  `bootstrap.seed` environment binding whose variable is unset no longer
  reads as an empty seed that refuses the start (#3748).
- A config `Loader` reused for a missing file no longer carries over the
  settings, the bootstrap seed included, of the file it read before;
  overrides and bindings set on it stay (#3748).
- The bootstrap keys are read from one read of the configuration file, so a
  file replaced while it is read cannot leave a bare seed of one version
  hidden by the other; a bare top-level `bootstrap.seed` or
  `bootstrap.seed_trust` key is refused as the nested form is; and a pin an
  embedding host sets as an override is no longer replaced by the
  environment or a bare file key (#3752).
- A config `Loader` reused for `Load("")` whose search finds no file no
  longer decodes the settings, the bootstrap seed included, of the file it
  read before (#3752).
- `devcluster` config generation refuses a `bootstrap.seed_trust` that is not
  one PEM public key before it writes any node file, so a private key given
  as the pin by mistake is not copied into every node's configuration
  (#3752).
