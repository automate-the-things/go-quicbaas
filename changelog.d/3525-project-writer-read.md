### Added

- **A project read over REST, gRPC and MCP returns its writer class
  (go-quicbaas#3525).** Create, get, get by name, update and list answer with
  `writer`: the class that manages the project (`seed`, `api`, `descriptor` or
  `controller`) and, for a controller, its `owner`. The server sets it, so a
  `writer` in a request is ignored, and a project without a record sends no
  `writer` key.
