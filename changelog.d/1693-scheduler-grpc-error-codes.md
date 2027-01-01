### Fixed

- Over gRPC, a scheduler call for a missing job, with an invalid job or
  schedule, or on a stopped scheduler now answers its documented status code
  instead of `INTERNAL` (#1693).
