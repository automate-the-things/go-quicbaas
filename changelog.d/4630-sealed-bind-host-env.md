### Fixed

- `quicbaasd` now reads `QUICBAAS_SERVER_SEALED_BIND_HOST` when the config file
  does not name `server.sealed_bind_host`. Before, the variable had no effect
  then, so a sealed node in a container listened on loopback only and could not
  be unsealed through its published port. The default stays loopback (#4630).
- When a wait step of the cluster integration targets times out, the target now
  prints the state of every container and the last 60 log lines of each node
  before it removes them (#4630).
