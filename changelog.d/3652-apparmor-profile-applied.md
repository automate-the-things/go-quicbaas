### Fixed

- The in-process container runtime now applies the configured AppArmor
  profile to a container's init and exec'd processes. Before, the profile
  was dropped and they ran unconfined. A profile that is not loaded now
  fails the start (#3652).
