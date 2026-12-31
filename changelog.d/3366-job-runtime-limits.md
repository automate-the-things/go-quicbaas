### Fixed

- The in-process container runtime applies a container spec's CPU limit and
  read-only root filesystem, and refuses host devices. All three were dropped
  without an error (#3366).
