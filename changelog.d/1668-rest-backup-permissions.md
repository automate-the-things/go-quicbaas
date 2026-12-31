### Fixed

- REST `POST /api/v1/backups/{id}/restore` and
  `POST /api/v1/backups/{id}/verify` now require `backup:restore` and
  `backup:verify`, as gRPC and MCP already did, instead of `backup:create`.
  A role that holds only `backup:create` must be given them to keep using
  those two REST routes (#1668).
