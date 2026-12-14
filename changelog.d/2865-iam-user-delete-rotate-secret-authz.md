### Security

- IAM: deleting a user takes `tenants:delete` on every transport. gRPC (`IAMService/DeleteUser`, `QRDBService/DeleteUser`) and MCP (`quicbaas_iam_user_delete`) took `users:delete`. The built-in roles that hold `users:delete` hold `tenants:delete` too (#2865).
- IAM: rotating an app's client secret takes `tenants:create` on MCP (`quicbaas_iam_app_rotate_secret`), as it already did on REST and gRPC. MCP took `tenants:update`, which a tenant Admin holds (#2865).
