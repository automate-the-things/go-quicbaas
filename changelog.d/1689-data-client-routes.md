### Fixed

- The SDK Transaction client's Execute works on the REST, MCP and gRPC transports, and the SDK Query client's Execute works on REST and MCP: each reaches the route, tool or RPC the server serves. A transaction with a compare is refused before it is sent on those transports, because a compare carries no entity type (#1689)
