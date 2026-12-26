### Added

- `sdk/go/inference` re-exports the inference provider extension point, so an adapter outside this repository needs only the SDK (#3811).

### Changed

- The inference provider extension point moved from `pkg/orchestration/inference` to `pkg/inference`. No type or behavior changed (#3811).
