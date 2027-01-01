### Added

- **A route, its pool and its connections belong to a tenant in the
  reverse-proxy engine** (#4334). `tenant` on a route and its pool names it, and
  `Deps.Dial` opens the connections to the pool in the tenant's network, so two
  tenants can use one backend address. On a listener without a tenant, each
  connection is counted for the tenant of its host, with the client hello.
  `client-ranges` lists the addresses a route is open to; any other is answered
  403, and a tenant's route without ranges admits nobody.

### Changed

- **`Meter` of the reverse-proxy engine has a second method, `Conn`** (#4334). A
  host that supplies a meter must add it. It counts one connection for a tenant,
  and its error refuses the handshake.
