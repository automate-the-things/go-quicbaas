### Fixed

- `POST /api/v1/tenants/{tenant_id}/apps` registers an application whose grant types use no redirect, such as client_credentials, without `redirect_uris`, as gRPC and MCP do. An application with authorization_code, or with no grant types, is still refused without one (#1665).
