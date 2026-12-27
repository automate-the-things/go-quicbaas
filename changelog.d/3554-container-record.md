### Fixed

- The in-process container runtime writes a container's record atomically and durably, so a crash during a create no longer makes every later sweep of leftover containers fail, and it reads the record only as a regular file (#3554).
