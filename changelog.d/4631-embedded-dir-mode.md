### Changed

- The embedded CLI refuses a data directory whose mode is not exactly 0700, instead of changing its mode: one that group or others can reach, and one its owner cannot use, such as a new directory narrowed by the umask. The refusal names the `chmod 700` command to run on it (#4631)