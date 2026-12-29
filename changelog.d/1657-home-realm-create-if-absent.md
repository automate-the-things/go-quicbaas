### Fixed

- Home-realm domain and host registration is create-if-absent:
  `HomeRealmDirectory.RegisterDomain` and `RegisterHost` bind a name to its
  first tenant with one guarded write (`PutIfAbsent`), re-registering by the
  owner still succeeds, and any other tenant gets `*HRDConflictError` naming
  the owner a guarded swap confirms (never a former owner a lagging read
  names; no owner when no read names the holder). A read failure is returned
  as is; `*HRDRegistrationContendedError` is returned only when the binding
  keeps changing during the registration. `NewHomeRealmDirectory` now returns `*HRDInvalidError` for a
  shared store without `PutIfAbsent` (#1657).
