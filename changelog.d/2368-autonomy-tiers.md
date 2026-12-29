### Added

- **A project binding names an autonomy tier** (#2368). `autonomy` is `review`,
  `merge` or `production`; without it the pipeline merges as before. `review`
  stops at the reviewed pull request. `production` merges and then waits until
  a ruler authorizes the merged commit with a comment on the issue, and records
  that authorization on the delivery; it runs no deployment. The field travels
  on every transport, and `quicbaas sdlc bind --autonomy` sets it.
