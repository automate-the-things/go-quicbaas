### Fixed

- **A disabled embedding provider is no longer reported as available (#1671).**
  The provider list and the provider info now give it the status `unavailable`
  with the last error `disabled`, on every transport. The list leaves it out
  unless the request includes unavailable providers.
