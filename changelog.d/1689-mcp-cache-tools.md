### Fixed

- Over MCP the SDK `Cache` client now reads the cache statistics and reads
  and updates the cache configuration: `GetCacheStats`, `GetCacheConfig` and
  `UpdateCacheConfig` call the tools the server registers and return their
  typed responses. An option the tool cannot carry (an entity type, a cleanup
  interval, a TTL that is not a whole number of seconds) is refused before
  anything is sent (#1689).
