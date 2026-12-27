### Fixed

- Background vector compactions and index rebuilds end before the server
  closes its storage: on shutdown the vector service refuses new operations,
  cancels its running jobs and waits for them within the shutdown timeout. A
  cancelled job is reported as failed, and a cancelled rebuild leaves the
  previous index in use (#1689).
