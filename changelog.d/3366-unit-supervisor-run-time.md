### Added

- The node agent's unit supervisor adds and removes one unit while the others
  run, picks a unit's launcher by its class, takes a unit that does not notify
  as ready when its process runs, runs an exit hook before it launches a unit
  again, and reports each unit's state, last exit and restart count. A unit
  started while its spent run is ending is launched again (#3366).
