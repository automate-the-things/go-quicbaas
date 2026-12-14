### Fixed

- IAM admin assignments (`/api/v1/admin/assignments`, `/api/v1/admin/users/{id}/assignments`, `/api/v1/admin/check-permission` and the matching `quicbaas_iam_admin_*` MCP tools) are platform-wide records and now answer 403 / PermissionDenied to any caller outside the system tenant (#2745).
- The MCP identity link, unlink and list tools and the WebAuthn credential tools are bound to the caller's tenant: another tenant's `tenant_id` is refused (#2745).
- Changing a user's roles on update (REST `PUT /api/v1/tenants/{tenant_id}/users/{user_id}` and MCP `quicbaas_iam_user_update`), and MCP user creation with roles, now require `roles:assign` in the target tenant, as REST and gRPC creation already did (#2745).
