### Fixed

- A tenant create with a caller-supplied ID that a leader election interrupts
  keeps its ID: the same request sent again finishes the tenant. Until then
  the tenant is listed with a `provisioning` state, and reading or using it
  answers `409` (#3010).
- A tenant `DELETE` whose engine cleanup failed can be sent again to finish
  the removal, and a create that reuses a deleted tenant's ID answers `409`
  (#3010).
