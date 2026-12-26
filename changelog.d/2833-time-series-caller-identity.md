### Changed

- Time-series batch writes, metric listings and retention policy reads and writes run as the caller who made them, so they now need the caller's own go-qrdb time-series permission. The retention of fleet device telemetry stays the platform's own work (#2833).

### Fixed

- The platform's service principal holds the four go-qrdb permissions its own named tasks need (#2833).
