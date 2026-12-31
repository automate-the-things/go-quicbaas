### Fixed

- A tenant create with a caller-supplied ID that a leader election interrupts
  keeps its ID: the same request sent again finishes the tenant. Until then
  the tenant is listed with a `provisioning` state, and reading or using it
  answers `409` (#3010).
- A tenant `DELETE` whose engine cleanup failed can be sent again to finish
  the removal, and a create that reuses a deleted tenant's ID answers `409`
  (#3010).
- A tenant create adopts an engine tenant only when its own record proves
  that it is that creation's, so a create whose ID the engine holds as
  another tenant answers `409` and leaves it untouched. A `DELETE` of an ID
  that has no tenant record answers `404` without touching the engine, and a
  `DELETE` marks the tenant `deleting` and removes its record last (#3010).
