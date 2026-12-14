### Security

- Deleting a user now takes `tenants:delete` on every transport: gRPC `IAMService/DeleteUser` and `QRDBService/DeleteUser` and the MCP `quicbaas_iam_user_delete` tool used to take `users:delete`, a narrower grant than the REST route's. The built-in roles that hold `users:delete` (SO, Admin) hold `tenants:delete` too, so they are not locked out (#2865).
- Rotating an OAuth2 app's client secret over MCP (`quicbaas_iam_app_rotate_secret`) now takes `tenants:create`, as REST and gRPC do, instead of `tenants:update`. In the built-in roles only the system tenant's Admin holds `tenants:create` in effect, so a tenant Admin is now refused secret rotation on MCP as on the other transports (#2865).
