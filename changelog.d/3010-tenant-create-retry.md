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
- A repeated tenant create or a `DELETE` answers `409` while another request,
  on any node, is still creating the tenant; after a node was lost this can
  last up to five minutes. After a leader election interrupted the engine's own
  create, both answer `409` for up to one minute, so that a `DELETE` cannot miss
  an engine tenant that is made late. Only a leader election keeps the ID: a cancelled
  create is rolled back, and a create the engine refuses leaves the ID free,
  unless a leader election interrupted an earlier try of the same create.
  A create whose last write landed although a leader election hid the answer
  returns the tenant (#3010).
- Creating a project in a tenant whose creation has not finished answers `409`
  and makes nothing (#3010).
- A self-registration that a leader election interrupts while its tenant is
  created frees the tenant ID when the registration expires, not at the next
  restart (#3010).
- The default provider accounts of a tenant whose creation has not finished
  are created when it finishes, not when the server starts (#3010).
- The `provisioning` state of an unfinished tenant is in the tenant lists of
  gRPC, the Go SDK and the CLI too (#3010).
