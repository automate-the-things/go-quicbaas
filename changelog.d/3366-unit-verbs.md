### Added

- The node agent's gRPC service starts, stops, restarts and lists the units it
  supervises (`StartUnit`, `StopUnit`, `RestartUnit`, `ListUnits`), and the
  agent's heartbeat carries their state in `units` and `units_total`. The
  control plane does not store or show the report yet, and `quicbaas fleet
  serve` supervises no units yet (#3366).
