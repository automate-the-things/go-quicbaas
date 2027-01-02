### Fixed

- Listing the versions of a missing secret answers not-found on REST, gRPC
  and MCP instead of an internal error. Any other failure of the version list
  keeps its own code, or is unavailable when it has none (#2751).
