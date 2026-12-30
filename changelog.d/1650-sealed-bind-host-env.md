### Fixed

- `quicbaasd` now honours `QUICBAAS_SERVER_SEALED_BIND_HOST`, the listen host
  of a node that is still sealed. The daemon ignored the variable unless
  the config file also set `server.sealed_bind_host`, so a sealed node in a
  container stayed on loopback and could not be unsealed from outside it. The
  variable wins over the file; the default stays `127.0.0.1` (#1650).
