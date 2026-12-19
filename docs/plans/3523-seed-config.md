# Design: bootstrap seed configuration (row #3523, slice 1)

This page states how a `bootstrap.seed` and a `bootstrap.seed_trust` value reaches a `Config`, how it is validated, how it is written back, and what a `Loader` keeps between Loads. It is the design the code slices of PR #3721 are checked against. docs/plans/3523.md stays the row's plan.

Every file:line below is at the head of PR #3721, commit 0b2959a4b3346b4b08cdac0cf30c65c418b625e2.

## Scope
- The top-level `bootstrap` block: `BootstrapConfig.Seed` (`bootstrap.seed`, pkg/config/config.go:2548) and `BootstrapConfig.SeedTrust` (`bootstrap.seed_trust`, pkg/config/config.go:2555).
- Both are `*string`. Nil means the key is absent. A non-nil pointer means the key is present, an empty or blank value included.
- Out of scope: the join-side `bootstrap` block under `raft` (`RaftBootstrapConfig`, pkg/config/config.go:2440 and :2504). Nothing here changes it.
- Out of scope: verifying and applying a seed (slices 2 and 3 of docs/plans/3523.md).

## Entry points
Each way a seed reaches a `Config`:
- Explicit-path Load: `Loader.Load(path)` calls `SetConfigFile` and `readFile` (pkg/config/loader.go:218-219). Viper's `ReadInConfig` (pkg/config/loader.go:55) decodes through the bootstrapdecode registry, which blanks a bare key (internal/bootstrapdecode/bootstrapdecode.go:109-118, `BlankNulls` at :145).
- Default-search Load: `Loader.Load("")` searches `quicbaas` in `.`, `/etc/quicbaas` and `$HOME/.quicbaas` (pkg/config/loader.go:194-203). The decode is the same as the explicit path.
- Missing file: an explicit path that does not exist (pkg/config/loader.go:220) and a search that finds nothing (pkg/config/loader.go:204-210). Both call `forgetFile` (pkg/config/loader.go:238 and :210) and decode the remaining sources.
- Environment: `QUICBAAS_BOOTSTRAP_SEED` and `QUICBAAS_BOOTSTRAP_SEED_TRUST` through `AutomaticEnv` (pkg/config/loader.go:172-174). `Unmarshal` does not list an environment-only key, so `bootstrapdecode.Decode` looks it up (internal/bootstrapdecode/bootstrapdecode.go:185-188). An empty variable is no value, as Viper reads it (internal/bootstrapdecode/bootstrapdecode.go:174).
- Bound flags: `BindFlags` binds no bootstrap flag (pkg/config/loader.go:405-432). A host may bind its own through `GetViper().BindPFlag`. A changed flag outranks the file through Viper's lookup.
- `GetViper().Set`: Viper's override layer, reached through `GetViper` (pkg/config/loader.go:545). It outranks every other source.
- `GetViper().MergeConfigMap`, `MergeConfig` and `ReadConfig`: they write Viper's config-file layer, the layer the file is read into. `ReadConfig` replaces the layer; the two merges write into it. `MergeConfig` and `ReadConfig` decode through the bootstrapdecode registry; `MergeConfigMap` merges a map that no decoder sees, so its nulls are blanked at Load by `keepHostNulls` (pkg/config/loader.go:70-78, called at :189).
- Package-level `LoadFromFile` (pkg/config/loader.go:563), `LoadFromEnv` (:570) and `Load` (:583): each builds a new `Loader` and calls `Load` once. No host layer exists.
- A copied Loader (`l2 := *l`): the copy shares the `*viper.Viper` (pkg/config/loader.go:35) and the observer closure set in `NewLoader` (pkg/config/loader.go:154), which writes to the original's `observed`.
- `SaveToFile` (pkg/config/loader.go:528-542): writes a `Config` to YAML. A seed written here reaches the next Load through the file.
- The devcluster generator: `GenerateConfigFiles` checks each node's pin (pkg/server/devcluster/config_generator.go:119-120) and `bootstrapYAML` renders the block, a blank value included (pkg/server/devcluster/config_generator.go:233-244).
- quicbaasd init: `runInlineInit` checks the loaded block first (cmd/quicbaasd/init.go:239), and `buildInitConfig` carries the operator's block into the init config (cmd/quicbaasd/init.go:485-487).
- quicbaasd's own decode does not use the `Loader`: it sets `bootstrapdecode.Option` on the global Viper (cmd/quicbaasd/main.go:288) and decodes with `bootstrapdecode.Decode` (cmd/quicbaasd/main.go:353).

## Validation
- One rule: a present key, null or blank included, is validated the same way whichever entry point supplied it. An absent key is no seed and no pin.
- Presence is kept by the decode, not by the validator. A null from a file or a host's `MergeConfig` or `ReadConfig` is blanked by the decoder (internal/bootstrapdecode/bootstrapdecode.go:113). A null in a layer no decoder fills is blanked by the Loader at each Load: the config-file layer (a host's `MergeConfigMap`) and the override layer (a host's `Set(key, nil)`, which Viper's lookup otherwise passes over as no value). The environment and a flag carry no null. A null default is no default, as Viper reads it.
- `Loader.Load` does not validate. The check is `seedguard.Validate` (internal/seedguard/seedguard.go:65) inside `seedguard.CheckStartup` (internal/seedguard/seedguard.go:88). It runs in:
  - `Validator.Validate` (pkg/config/validator.go:141), through `validateBootstrap` (pkg/config/validator.go:634) and `BootstrapConfig.checkStartup` (pkg/config/config.go:2566);
  - quicbaasd `runDaemon` (cmd/quicbaasd/main.go:928) and `runInlineInit` (cmd/quicbaasd/init.go:239);
  - `server.NewServer` (pkg/server/server.go:953) and `Server.initialize` (pkg/server/server.go:1140).
- The pin alone is checked with `seedguard.TrustKey` (internal/seedguard/seedguard.go:103) before anything is written: in `SaveToFile` (pkg/config/loader.go:529-533) and in the devcluster generator (pkg/server/devcluster/config_generator.go:119-120).

## Persistence
- `SaveToFile` writes the `Config` it is given, marshalled with `yaml.Marshal` (pkg/config/loader.go:534). It writes no Viper state: a value a host set through `GetViper` and never decoded into that `Config` is not written.
- A present key is written as present: `omitempty` drops only a nil pointer, so an empty seed is written as `seed: ""` (`TestBootstrap_EmptySeedIsNotOmitted`, `TestBootstrap_BlankTrustIsNotOmitted`).
- The pin is checked before writing (pkg/config/loader.go:529-533). A refused pin is a `ConfigSectionValidationError` for section `bootstrap`, and the destination is left untouched.
- A nil `Config` is refused before anything else with `api.NewNilConfigError` (pkg/api/errors_config.go), an existing typed error. `SaveToFile` adds no exported name.
- A dropped file is a Load that finds no file, after a Load that read one. The file's settings are not in that Load's `Config`. A seed a host supplied stays, by each route:
  - `Set`: the override layer; the file never touched it.
  - A bound flag and the environment: their own layers; the file never touched them.
  - `MergeConfigMap` and `MergeConfig`: the host's config-file layer, held apart from the file's values (see Loader state lifetime). The seed stays, equal to the file's value or not.
  - `ReadConfig`: the host's layer replaces the earlier one and stays whole.
  - A seed only the dropped file supplied is gone.

## Loader state lifetime
- Between Loads a `Loader` holds its `*viper.Viper` and nothing else. It keeps no decoded map, no snapshot of the file and no observer.
- Viper's config-file layer, between Loads, holds only what a host supplied (`MergeConfigMap`, `MergeConfig`, `ReadConfig`), or nothing. The file's settings are never left in it.
- During a Load:
  1. The Loader takes the host's layer as it is, blanks its null bootstrap keys and those of the override layer.
  2. It reads the file. A found file is decoded into its own map by Viper's `ReadInConfig`.
  3. It installs, as the layer for this decode, a copy of the file's map with the host's layer merged over it: a host-supplied value outranks the file's, as a merge after a read does in Viper.
  4. It decodes, applies the environment overrides and derives the WAL directory.
  5. On every return, error returns included, it puts the host's layer back as it was taken.
- Released after each Load: the file's map and the merged decode layer. Nothing decoded outlives the Load except the returned `Config`.
- The file's settings reach a caller through the returned `Config`. A host that reads a file value through `GetViper()` between Loads gets no value for it. No caller in the repository does.
- A copy (`l2 := *l`) shares the `*viper.Viper` and so the host's layers. It shares no other state, and both copies can Load.
- Viper publishes no accessor for its config-file and override layers. internal/bootstrapdecode reaches them as `IsFileLayer` does today (internal/bootstrapdecode/bootstrapdecode.go:120-140), by the unexported field, and its tests fail if a Viper release renames a field. The accessors are internal and pkg/config exports nothing new.
- `NewLoader` builds the Viper with `bootstrapdecode.New` and sets no config type and no layer. `Load` still sets YAML (pkg/config/loader.go:171): a node configuration is YAML whatever its file name.

## Findings

### pkg/config/loader.go:54
Current code: pkg/config/loader.go:54, `readFile` sets `l.observed = nil` before `ReadInConfig`; when no file is found nothing is observed again, and `keepHostNulls` (pkg/config/loader.go:70-78) only blanks a layer it finds among `observed`.
Failure: `Load` of a missing file, then a host `GetViper().MergeConfigMap({"bootstrap": {"seed": nil}})`, then `Load` of a missing file again: the null is not blanked, decodes as no seed, and the seed check never runs.
Design: the Loader keeps no history; each Load takes Viper's current config-file layer and blanks its null bootstrap keys, whatever ran before.
Test: `TestLoader_HostNullMergedAfterMissIsPresent`

### pkg/config/loader.go:116
Current code: pkg/config/loader.go:116, `dropSettings` deletes from the layer every key whose value is `reflect.DeepEqual` to the file's value as read.
Failure: `Load` of a file with `seed: /a`, then a host `MergeConfigMap({"bootstrap": {"seed": "/a"}})`, then `Load` of a missing file: the host's seed is dropped with the file's, and the `Config` has no seed.
Design: value comparison cannot hold. `MergeConfigMap` writes into the same map and leaves no mark of an equal value. The file's values are instead never left in Viper's layer between Loads (see Loader state lifetime), so a dropped file removes nothing a host supplied. `dropSettings` and `forgetFile` are removed. `TestLoader_ReusedLoaderKeepsHostSeedAfterFileLoad` keeps its expectation.
Test: `TestLoader_HostSeedEqualToFileSurvivesMiss`

### pkg/config/loader.go:58
Current code: pkg/config/loader.go:58, `readFile` takes `l.observed[len(l.observed)-1]`; the observer set in `NewLoader` (pkg/config/loader.go:154) appends to the original Loader's `observed`.
Failure: `l2 := *l` then `l2.Load(path)` of an existing file: the decode appends to `l.observed`, `l2.observed` stays empty, and the index panics.
Design: no observer and no `observed` field. The Loader's state is its Viper, which a copy shares.
Test: `TestLoader_CopiedLoaderLoads`

### pkg/config/loader.go:158
Current code: pkg/config/loader.go:158, `NewLoader` sets config type YAML and reads an empty layer (:159).
Failure: a host calls `GetViper().SetConfigFile("host.toml")` and `ReadInConfig` before the first Load: the TOML file is parsed as YAML and fails to read.
Design: `NewLoader` installs no layer and no config type. Each Load finds the layer it needs, or none.
Test: `TestNewLoader_SetsNoConfigType`

### pkg/config/loader.go:154
Current code: pkg/config/loader.go:154, every decode, a host's `ReadConfig` or `MergeConfig` included, appends its map to `observed`, emptied only by the next `readFile` or `keepHostNulls`.
Failure: a host reads a large configuration through `GetViper().ReadConfig` many times between Loads: every decoded map stays reachable from the Loader.
Design: no observer and no list. Nothing decoded is kept by the Loader.
Test: `TestLoader_HostReadsRetainNoDecodedMaps`

### pkg/config/loader.go:529
Current code: pkg/config/loader.go:529, `SaveToFile` reads `cfg.Bootstrap.SeedTrust` without checking `cfg`.
Failure: `SaveToFile(nil, path)` dereferences a nil `Config` and panics.
Design: `SaveToFile` returns `api.NewNilConfigError("config.Loader.SaveToFile")` for a nil `Config` and writes nothing. No exported name is added.
Test: `TestLoader_SaveToFileRefusesNilConfig`

## Tests
New, all in pkg/config/loader_seed_sources_test.go:
- `TestLoader_HostNullMergedAfterMissIsPresent`: missing-file and no-file Load, then a merged null seed and seed_trust, nested and dotted, then Load again; the key is present and blank, and `Validate` refuses it.
- `TestLoader_HostSetNullSeedIsPresent`: `GetViper().Set("bootstrap.seed", nil)` over a file seed and over a default; the key is present and blank, and `Validate` refuses it.
- `TestLoader_HostSeedEqualToFileSurvivesMiss`: a host merge equal to the file's seed, by `MergeConfigMap` and by `MergeConfig`, then a missing-file and a no-file Load; the host's seed is kept and the file's other settings are not.
- `TestLoader_HostMergeOutranksFile`: a host merge before a Load that reads a file; the host's seed is the one decoded.
- `TestLoader_CopiedLoaderLoads`: Load through a copy and through the original, in turn; no panic, and each reads its file.
- `TestNewLoader_SetsNoConfigType`: a host reads a TOML file through `GetViper()` before the first Load and gets its values.
- `TestLoader_HostReadsRetainNoDecodedMaps`: a host reads a large configuration through `GetViper().ReadConfig` many times between Loads; after a GC the heap in use stays within a bound far below the total read.
- `TestLoader_SaveToFileRefusesNilConfig`: `SaveToFile(nil, path)` returns an error that is an `*api.NilConfigError` through `errors.As`, and no file is created.

Existing tests whose expectation the design changes: none. These run the changed paths and keep their expectations:
- `TestLoader_ReusedLoaderKeepsHostSeedAfterFileLoad`: the host's layer is put back after the file Load, so both of its updates survive the miss.
- `TestLoader_KeepsHostSuppliedFileLayer`: a host merge before a missing-file Load is the host's layer and is kept; the file of an earlier Load is not in the layer.
- `TestLoader_HostMergedNullBootstrapKeyIsPresent`: the merged null is blanked from the layer at each Load.
- `TestLoader_ReuseMissingFileDropsPreviousSeed`, `TestLoader_ReuseDiscoveryMissDropsPreviousSeed`: the file's seed is not in the layer after its Load; the `Set` override is another layer.
- `TestLoader_SaveToFileRefusesNonPublicKeyPin`: the pin check stays before the write.
- `TestLoader_YAMLInJSONNamedFile`: `Load` still sets YAML.

## Slices
The three slices land as one commit on the branch of PR #3721: they change the same Load path and are listed apart for review.

### Slice 1: seed-config-layer-read
After: none
Blocked by: none
Issue: none
Files: `pkg/config/loader.go`, `internal/bootstrapdecode/bootstrapdecode.go`, `internal/bootstrapdecode/bootstrapdecode_test.go`, `pkg/config/loader_seed_sources_test.go`
Tests: `TestLoader_HostNullMergedAfterMissIsPresent`, `TestLoader_HostSetNullSeedIsPresent`, `TestLoader_CopiedLoaderLoads`, `TestNewLoader_SetsNoConfigType`, `TestLoader_HostReadsRetainNoDecodedMaps`
Closes: pkg/config/loader.go:54, :58, :154, :158. `NewObserved`, the observer and `observed` go; the Loader reads and blanks Viper's config-file and override layers at each Load; `readFile` takes the layer its own read installed; `NewLoader` sets nothing. The tests of removed bootstrapdecode functions move to the accessors that replace them.
Transports: none; node configuration only.

### Slice 2: seed-config-file-apart
After: slice 1
Blocked by: none
Issue: none
Files: `pkg/config/loader.go`, `pkg/config/loader_seed_sources_test.go`
Tests: `TestLoader_HostSeedEqualToFileSurvivesMiss`, `TestLoader_HostMergeOutranksFile`
Closes: pkg/config/loader.go:116. The Loader merges the host's layer over the file's map for the decode and puts the host's layer back on every return; `forgetFile`, `dropSettings` and the `file` and `read` fields go.
Transports: none; node configuration only.

### Slice 3: seed-config-save-nil
After: slice 2
Blocked by: none
Issue: none
Files: `pkg/config/loader.go`, `pkg/config/loader_seed_sources_test.go`
Tests: `TestLoader_SaveToFileRefusesNilConfig`
Closes: pkg/config/loader.go:529.
Transports: none; node configuration only.
