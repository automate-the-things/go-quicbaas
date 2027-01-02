### Fixed

- A tenant create with a caller-supplied ID whose outcome is unknown, such as
  after a leader election, keeps its ID: the same request sent again finishes
  the tenant. Until then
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
- A tenant `DELETE` marks the tenant before it removes anything. One that stops
  part-way leaves the tenant listed as `deleting`, and sending it again
  finishes the removal. A `DELETE` of an unfinished tenant whose ID the engine
  holds as another tenant removes only the unfinished tenant's record. A second
  `DELETE` answers `409` while the first one still works, and for up to five
  minutes after the node that ran the first one was lost (#3010).
- The access policies of a tenant apply until its `DELETE` has removed its
  engine tenant. When they cannot be loaded, those that the server loaded last
  still apply. If it has loaded none since it started, every request in that
  tenant is denied, its `DELETE` included, until they can be read again; while
  its barrier is sealed, requests on the barrier are still decided. Once the
  `DELETE` has emptied the tenant's own store, platform-wide policies and roles
  decide the requests on its barrier and its `DELETE`, and all others are
  denied. The policies of the other tenants load as before (#3010).
- A repeated tenant create or a `DELETE` answers `409` while another request,
  on any node, is still creating the tenant; after a node was lost this can
  last up to five minutes. After a leader election, or a deadline or a
  cancellation that the engine itself reports, interrupted the engine's own
  create, both answer `409` for up to one minute, so that a `DELETE` cannot miss
  an engine tenant that is made late. A create that its caller cancels, or whose
  own deadline passes, is rolled back. A create the engine refuses leaves the ID
  free, unless an earlier try of the same create was interrupted. A rollback that cannot remove
  the tenant's contents stops there and keeps the tenant listed.
  A create whose last write landed although a leader election hid the answer
  returns the tenant (#3010).
- Creating a project in a tenant whose creation has not finished answers `409`
  and makes nothing (#3010).
- A self-registration whose tenant creation fails and leaves an unfinished
  tenant removes that tenant when the registration expires, not at the next
  restart. This also holds when the tenant's record cannot be read after the
  failure, and when the tenant's ID is already retired (#3010).
- A name whose tenant was deleted can be used for a self-registration again.
  The ID of the deleted tenant stays retired, so the new tenant gets the next
  free ID, such as `acme-inc-2` (#3010).
- The default provider accounts of a tenant whose creation has not finished
  are created when it finishes, not when the server starts or when the
  tenant's barrier is initialized or unsealed. When a tenant's record cannot
  be read, its accounts are skipped and a warning names the tenant (#3010).
- The `provisioning` state of an unfinished tenant is in the tenant lists of
  gRPC, the Go SDK and the CLI too (#3010).
