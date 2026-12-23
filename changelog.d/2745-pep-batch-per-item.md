### Security

- The Go SDK's gRPC and Unix transports now decide every item of a PEP
  `CheckBatch` with its own subject, tenant, action and context. They used
  the subject, action and context of the first item for the whole batch, so
  a later item could get the answer meant for another subject. The batch is
  sent as one RPC for each run of consecutive items that share these
  values, the answers stay in request order, and `StopOnDeny` sends no
  further run after a denial. A malformed item now refuses the whole batch
  before anything is sent, and an answer with the wrong number of results
  is an error instead of a shifted batch (#2745).
- The Go SDK's `PEPClient.CheckBatch` now fails closed on every transport.
  A result without a boolean `allowed` counts as a denial, so `AllAllowed`
  can no longer be true for it, and its `reason` or `error` text is kept.
  A result that is not an object, a `results` value that is not an ordered
  list, and an answer whose number of results does not match the requests
  (or, with `StopOnDeny`, is shorter without ending in a denial) are errors
  and return no results (#2745).
