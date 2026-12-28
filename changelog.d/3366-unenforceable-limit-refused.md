### Fixed

- A unit with a memory or CPU limit is no longer started on a node whose
  cgroup placement is disabled, where nothing would enforce the limit.
  `CgroupManager.Prepare` returns an `UnenforceableLimitError` that names the
  unit and its limits; a unit without limits runs as before (#3366).
