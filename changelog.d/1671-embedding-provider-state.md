### Fixed

- **A disabled embedding provider is no longer reported as available (#1671).**
  The provider list and the provider info now give it the status `unavailable`
  with the last error `disabled`, on every transport. The list leaves it out
  unless the request includes unavailable providers.
- **The Go SDK's REST transport refuses the embedding methods `Search`, `Upsert`,
  `Delete` and `Get` (#1671).** The server has no route for them. They now return
  an unimplemented error and send no request.
