### Added

- `pkg/serviceplane` gains the job manifest layer for service jobs: a signed
  `JobManifest` (a unit with completions, parallelism, a backoff limit, an
  active deadline, a cron schedule and a restart policy), `SignJob` and
  `Keyring.VerifyJob` under a job signing domain, the job's placement request
  with its full name as the group, and the stored `Job`, `JobRun` and
  `JobInstance` records with their typed errors (#3537).
