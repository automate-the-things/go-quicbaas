### Added

- The in-process container runtime writes a unit state file (init pid, init start time, cgroup, and log paths for a start whose output goes to the bundle's logs) atomically into each started container's bundle and lists it with the containers an earlier agent process left, which stay listed for clean-up when the file is unusable, the record a restarted agent adopts a running unit by (#3554).
