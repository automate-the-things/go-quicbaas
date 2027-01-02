### Added

- The unit supervisor can run a unit as a container on the in-process container
  runtime. The container's cgroup is made inside the unit's own leaf, and the
  container is refused unless its image is pinned by digest, it drops every
  capability, and its processes and CPU are bounded. Only a broker unit may use
  the host network or add capabilities (#3366).
