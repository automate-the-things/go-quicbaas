### Fixed

- The OAuth client list over REST and gRPC (`quicbaas oauth2 client list`,
  `quicbaas iam app list`) returns every client of the tenant, where it
  stopped at 100, and the register examples in the command help include the
  redirect URI the REST API requires (#1665).
