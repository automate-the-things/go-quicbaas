### Fixed

- `quicbaasd start` now reads `QUICBAAS_SERVER_SEALED_BIND_HOST` when the
  config file does not name `server.sealed_bind_host`. Before, the variable
  reached only the config loader, so a node told to open its sealed window
  to remote officers kept it on loopback and refused every remote request.
  The loopback default is unchanged (#4634).
