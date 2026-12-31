### Fixed

- **A service job survives the loss of a node (#3537).** An instance on a
  node whose placement lease expired stayed running on the record, so its run
  never ended. It now fails with a reason naming the lost node, and is retried
  on another node within the job's backoff limit. A node that returns halts
  what it still runs of it.
- **A service job's instances start and finish within seconds (#3537).** A
  node launched them and read their exits once a minute; it now does so every
  five seconds.
