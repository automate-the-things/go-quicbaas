### Fixed

- The in-process container runtime checks that a file in a container's bundle is a regular file before it opens it for reading, so a device node put there is never opened (#3554).
