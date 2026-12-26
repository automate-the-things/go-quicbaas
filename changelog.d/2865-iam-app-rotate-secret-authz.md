### Security

- IAM: rotating an app's client secret takes `tenants:update` on REST, gRPC (`RotateAppSecret`) and MCP (`quicbaas_iam_app_rotate_secret`), the grant updating an app takes. REST and gRPC took `tenants:create`, which no tenant's own Admin can hold; a tenant Admin can now rotate the secrets of its tenant's apps. A role that rotated secrets with `tenants:create` alone needs `tenants:update` (#2865).
