### Fixed

- A backup retention policy with a maximum count now deletes the oldest
  backups (#3438). Before, it deleted an arbitrary set, which could include
  the newest backup.
