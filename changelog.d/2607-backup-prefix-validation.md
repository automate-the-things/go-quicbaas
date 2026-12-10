### Changed

- The backup storage prefix and backup IDs are now validated, the prefix at
  startup and IDs on every call (#2607). A prefix with a trailing slash such
  as `backups/`, or with any empty segment, `.` or `..`, now fails at startup
  and must be written without it (`backups`). An invalid backup ID is
  answered as invalid input (400 over REST).
