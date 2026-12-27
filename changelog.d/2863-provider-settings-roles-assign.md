### Fixed

- The MCP federation provider update tool now refuses arguments that name `default_roles` unless the caller holds `roles:assign` in the target tenant, as it already did for `auto_provision` and `allow_linking` and as the gRPC `UpdateProvider` does (#2863).
