### Fixed

- Cancelling a job that has already ended no longer replaces its record with
  a failure, and the record of a cancelled job keeps its runner and task
  (#1677).
