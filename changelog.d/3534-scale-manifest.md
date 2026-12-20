### Added

- Service manifests gain the `scale` (`replicas`, `perNode`,
  `stableIdentity`, `minAvailable`) and `rollout` (`strategy`, `maxSurge`,
  `maxUnavailable`) fields, validated and signed, and ordinal instance names
  `<name>-<ordinal>.<namespace>`. An empty `perNode` matches every node, and
  `minAvailable` with `perNode` must be 0. Until later releases serve them,
  deploy, and a release redeploy alike, refuse a replica count other than
  one (0 included), `perNode`, `stableIdentity`, a `minAvailable` other than
  0, the `rolling` strategy, and a `maxSurge` other than 1 or a
  `maxUnavailable` other than 0 (#3534).
- A release redeploy that these checks refuse leaves the previous release
  and its instances in place, both slots included: the rollout controller
  runs the checks as it plans the rollout, before any slot is filled, and
  only once the release verifies and names the redeploying tenant (#3534).
- A signed manifest or release whose scale writes `"perNode": null` is
  refused, and a `perNode` that would sign as `null` is refused when signed
  (#3534).
- A job manifest that carries `scale` or `rollout`, even as `null`, is
  refused when signed and when verified (#3534).
