### Fixed

- A unit the supervisor stops now receives SIGTERM once. Before, it received
  it twice, which could cut an orderly stop short (#3366)
- A unit no longer inherits the supervisor's `WATCHDOG_PID`, which turned the
  unit's keep-alives off and had it restarted (#3366)
