### Fixed

- CLI: `quicbaas channel serve` answers `initialize` as the MCP protocol defines, with `protocolVersion`, `serverInfo` and capability objects. The reply had `server_info` and no `protocolVersion`, so a standard client refused it. The `reply` and `permission_relay` switches are now under `capabilities.experimental["quicbaas/channel"]` (#1692).
