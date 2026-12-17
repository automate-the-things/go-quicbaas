### Added

- Node configuration gains a top-level `bootstrap` block: `bootstrap.seed` names the signed seed and `bootstrap.seed_trust` pins the PEM public key its signature is checked against; `BootstrapConfig.Validate` refuses a seed with no pinned key (`ErrSeedWithoutTrust`) and a `seed_trust` that is not a single PEM public key (`ErrSeedTrustNotPublicKey`) (#3523).
