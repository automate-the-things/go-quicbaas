### Fixed

- Over REST the SDK cache client called paths the server does not serve, so
  every call failed. It now reads the cache statistics and configuration,
  clears the cache and updates the L1 size and lifetime, and it refuses a
  request the routes cannot carry (an entity type filter, a cleanup interval,
  a lifetime that is not whole seconds) before sending it (#1689).
