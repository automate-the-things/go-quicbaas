# Design: bootstrap seed configuration (row #3523)

This page states what `bootstrap.seed` and `bootstrap.seed_trust` are in the one configuration system (row `product-configuration`, [3854.md](3854.md)), how they are validated, and how the settings a signed seed carries reach the cluster. [3523.md](3523.md) stays the row's plan.

## Scope
- The top-level `bootstrap` block: `BootstrapConfig.Seed` (`bootstrap.seed`) and `BootstrapConfig.SeedTrust` (`bootstrap.seed_trust`) in `pkg/config/config.go`.
- Both are `*string`. Nil means the key is absent. A non-nil pointer means the key is present, an empty or blank value included.
- Out of scope: the join-side `bootstrap` block under `raft` (`RaftBootstrapConfig`).
- Out of scope: verifying and applying a seed (slices 2 and 3 of [3523.md](3523.md)).

## What runs today
- The block, its pointers and its checks are built (slice 1 of [3523.md](3523.md)). quicbaasd decodes the block on its own Viper through `internal/bootstrapdecode`, which keeps a bare key present.
- `seedguard.CheckStartup` (`internal/seedguard`) runs before any path that can initialise a node writes state. It returns `seedguard.Validate`'s typed errors, and it refuses any configured seed, because no build applies a seed yet. Slice 3 of [3523.md](3523.md) lifts that refusal.
- `Loader` in `pkg/config/loader.go` also decodes the block and lets a host supply it through `GetViper()`. No binary uses `Loader`.
- This stands until row `product-configuration` replaces both loaders.

## The two keys in the one system
- Both are node keys: scope `node`, apply `restart`. They are read on every start from the file, the environment (`QUICBAAS_BOOTSTRAP_SEED`, `QUICBAAS_BOOTSTRAP_SEED_TRUST` in quicbaasd) and their generated flags, in the one order: flag, environment, file, default. Neither has a default.
- Neither is ever stored. The pin is what a node trusts before a store exists.
- The pinned seed key is go-qrdb's setting `bootstrap.seed_trust` (go-qrdb `service-principals`): one public key, or two for a hybrid seed, one for each signature of its scheme. go-quicbaas declares the key of that name only until the go-qrdb release it takes has it; from then on it is a lower layer's key ([3854.md](3854.md)): it leaves `Config`, the file keeps the name, and go-qrdb validates the value. `bootstrap.seed` stays go-quicbaas's.
- Presence: a present key, null or blank included, is validated the same way whichever source supplied it. An absent key is no seed and no pin. An empty environment variable is no value.
- Validation is `seedguard.Validate`, called from the struct's `Validate`: a blank seed, a seed without a pin, and a pin that is not exactly one PEM `PUBLIC KEY` block are each a typed error, reported with every other configuration error.
- A host supplies the two keys through the same three sources under its own prefix. `Loader`'s host layers (`GetViper().Set`, `MergeConfigMap`, `MergeConfig`, `ReadConfig`) and `SaveToFile` go with `Loader`.

## The settings a seed carries
- The cluster-wide settings in a signed seed are cluster keys of go-qrdb `stored-configuration`. The first-boot apply (go-qrdb `firstboot-seed`, slice 3 of [3523.md](3523.md)) writes each one once, put-if-absent, into the replicated system store.
- A cluster key that the signed seed carries and a node's file also sets: the seed's value is written at the first start. A node's file that gives a different value for that key is a start error that names the key; nothing is written and the node does not start.
- From then on the stored value is the value on every node. It is changed through the settings API, never by presenting a seed again: a different seed presented to an initialised cluster is refused with a typed error and no write.

## Slices
- `seed-config-layer-read`, `seed-config-file-apart` and `seed-config-save-nil` are not built. Each reworks how `Loader` holds Viper's layers between Loads, and `Loader` is replaced.
- The two keys get their scope and apply tags in slice `declare` of [3854.md](3854.md) and move to the one loader in its slice `daemon-loader`. `internal/bootstrapdecode` goes in that slice if the one loader keeps a bare key present; `internal/seedguard` stays.

## Tests
- On the one loader, by each source (file, environment, flag): a present seed with no pin is refused; a bare `seed:` key in a file is present and refused as blank; a pin that is not one public key is refused; a block with neither key is valid.
- At the first start with a signed seed: a cluster key the seed carries is stored with the seed's value; a node's file that gives the same key a different value stops the start with a typed error that names the key, and no record is written.
- `internal/seedguard`'s tests stay as they are.
- The tests in `pkg/config` that exercise `Loader` go with it.

## Open questions
1. Whether any host must supply `bootstrap.seed` in process, not through the file, the environment or a flag. No caller in this repository does.
