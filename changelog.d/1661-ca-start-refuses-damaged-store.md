### Fixed

- Server start-up refuses a CA store it cannot load: a new certificate
  authority is created only when the store holds none, and any other load
  failure stops the start with a typed error (`server.ErrCAStoreUnloadable`)
  that wraps the cause. A store that holds part of a CA is refused the
  same way, naming each missing certificate or key (#1661).
