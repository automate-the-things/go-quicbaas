### Fixed

- A unit with a memory or CPU limit is no longer started on a node whose
  cgroup placement is disabled, where nothing would enforce the limit.
  `CgroupManager.Prepare` returns an `UnenforceableLimitError` that names the
  unit and its limits; a unit without limits runs as before (#3366).
- The systemd unit that a node deploy installs sets `Delegate=yes`, so the
  node agent has a control group tree of its own to set unit limits in
  (#3366).
