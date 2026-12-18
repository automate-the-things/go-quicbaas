### Fixed

- **Vector and time-series calls reach go-qrdb as their caller** (#2833).
  Vector calls of a tenant user ran as the platform service principal while
  they bound the user's tenant, and the batch write, retention and
  metric-listing calls of the time-series storage dropped the caller's
  context; go-qrdb refused both as a tenant mismatch. Each call now keeps the
  caller's identity and tenant. A call that carries no identity but binds a
  tenant other than the system tenant is refused with
  `AnonymousTenantCallError` instead of running as the service principal.
- **A role call that names no tenant is refused** (#2833). The role store no
  longer reads an empty tenant as the system tenant; it refuses the call with
  `EmptyRoleTenantError` before go-qrdb is asked.
