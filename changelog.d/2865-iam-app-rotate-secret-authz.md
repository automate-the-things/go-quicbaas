### Security

- IAM: rotating an app's client secret takes `tenants:create` on MCP (`quicbaas_iam_app_rotate_secret`), as it already did on REST and gRPC. MCP took `tenants:update`, which a tenant Admin holds (#2865).
