### Fixed

- `fleet serve` now stops and exits with status 1, naming the cause, after
  three failed re-registrations in a row; before, the process stayed up
  without heartbeats until someone restarted it (#1680).
