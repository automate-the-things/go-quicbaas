### Changed

- Generating MFA backup codes, requesting a GDPR data export and creating a
  session in a tenant are the tenant's own operations: the system
  administrator naming another tenant is refused with 403 on REST, as gRPC
  and MCP already refuse it (#2945). A user generates their own backup codes
  under `users:update` and requests their own export under `users:read`;
  doing either for another account, and creating any session, still needs
  `tenants:create` in the tenant. An export's requester, which its audit
  events name, is the authenticated caller, whatever `requested_by` says.
