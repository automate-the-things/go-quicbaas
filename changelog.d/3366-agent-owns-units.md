### Added

- The node agent owns a unit supervisor when it is given one: it starts the units
  ahead of its spawn server and stops them, dependents first, after it. A unit
  that cannot start keeps down only the units that depend on it (#3366).
