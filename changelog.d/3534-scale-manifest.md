### Added

- Service manifests gain the `scale` (`replicas`, `perNode`,
  `stableIdentity`, `minAvailable`) and `rollout` (`strategy`, `maxSurge`,
  `maxUnavailable`) fields, validated and signed, and ordinal instance names
  `<name>-<ordinal>.<namespace>`. A `perNode` given but empty is invalid, and
  `minAvailable` with `perNode` must be 0. Until later releases serve them,
  deploy, and a release redeploy alike, refuse a replica count other than
  one (0 included), `perNode`, `stableIdentity`, a `minAvailable` other than
  0, and the `rolling` strategy (#3534).
- A release redeploy that these checks refuse leaves the previous release
  and its instances in place; the checks run only once the release verifies
  and names the redeploying tenant (#3534).
- A signed manifest or release whose scale writes `"perNode": null` is
  refused, as an empty `perNode` is (#3534).
- A job manifest that carries `scale` or `rollout`, even as `null`, is
  refused when signed and when verified (#3534).
