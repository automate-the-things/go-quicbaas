### Added

- Service manifests gain the `scale` (`replicas`, `perNode`,
  `stableIdentity`, `minAvailable`) and `rollout` (`strategy`, `maxSurge`,
  `maxUnavailable`) fields, validated and signed, and ordinal instance names
  `<name>-<ordinal>.<namespace>`; deploy refuses a scale other than one
  replica, and the rolling strategy, until they are served (#3534).
