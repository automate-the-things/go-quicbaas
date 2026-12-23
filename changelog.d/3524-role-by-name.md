### Added

- IAM: a role is read by its name in the tenant, with the permission a read by ID takes: `RoleClient.GetByName` in `sdk/go`, `GET /api/v1/tenants/{tenant_id}/roles/by-name/{name}`, the gRPC method `IAMService/GetRoleByName`, the MCP tool `quicbaas_iam_role_get_by_name` and `quicbaas iam role get --name`. gRPC and Unix refuse role administration, this lookup included (#3524).
- CLI: `quicbaas iam role create` and `iam role update` take `--permissions`, the comma-separated list of permissions the role grants (#3524).

### Fixed

- CLI: `quicbaas iam role update --name` now renames the role; it sent the new name as the display name, which the role record does not store, so the name stayed as it was (#3524).
