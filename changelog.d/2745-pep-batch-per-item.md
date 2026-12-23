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
