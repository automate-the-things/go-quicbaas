### Changed

- The node measurement log, the launch bindings and the signed cluster manifest have a store of their own, apart from the Verifier's endorsements and reference values. Their keys do not change: a node keeps its log and its bindings over the upgrade (#1663).

### Removed

- The Go SDK no longer exports `MeasurementLogStore`, `NewMeasurementLogStore`, `ErrMeasurementLogStoreConfig` and `NewMeasuredLaunchRuntime`. A host turns on measured launches with `WithMeasuredLaunch` (#1663).

### Security

- A measured launch is refused before it extends the launch register when its image digest or configuration digest is not a lowercase `sha256`, `sha384` or `sha512` digest of the right length, or when its trust label has a control character. Replay of a measurement log refuses such an entry too, so two different launches cannot have the same measurement (#1663).
