### Changed

- Generating MFA backup codes, requesting a GDPR data export and creating a
  session in a tenant are the tenant's own operations. On REST they take
  `users:update` (`users:read` for the export request) instead of
  `tenants:create`, so the tenant's admin runs them; the system administrator
  naming another tenant is refused with 403, as gRPC and MCP already refuse
  it (#2945).
