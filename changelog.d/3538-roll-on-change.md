### Added

- A service rolls out again when a parameter it references with
  `rollOnChange: true` changes. The rollout leader checks once a minute and
  rolls the running signed release, unchanged, through the same A/B rollout. A
  roll that fails is not repeated for the same versions. A service deployed from
  a manifest and never rolled as a release is not rolled, and secret references
  are not followed yet (#3538).
