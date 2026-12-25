### Fixed

- Go SDK: an MCP request refused with HTTP 401, the session start included,
  now returns an error for which `sdkerrors.IsUnauthorized` is true, as on the other transports
  (#3423). mcp-go's `transport.ErrAuthorizationRequired` stays reachable
  through `errors.Is` and `errors.As`.
