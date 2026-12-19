### Security

- A system-tenant caller that names another tenant in the URL is refused that tenant's data with 403: reads, policy evaluations and responses carrying second-factor secrets are refused, and so are writes to its users, roles, applications and policies. The system tenant keeps lifecycle access only (update the tenant record, set its quotas, delete it) and may invite the tenant's first owner while the tenant has no active owner (#2890).
