### Fixed

- A vector index rebuild job now drops its replay log before it is reported
  finished (#3992). Before, a caller could see the job finished while its log
  was still registered.
