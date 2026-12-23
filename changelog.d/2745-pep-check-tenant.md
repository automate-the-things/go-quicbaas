### Security

- The MCP tools `quicbaas_pep_check` and `quicbaas_pep_check_batch` now
  answer a policy check only for the caller's own tenant, as gRPC does: a
  `tenant_id` that names another tenant, or the system tenant, is refused
  with a forbidden error, for a system-tenant caller too. A batch resolves
  the tenant of every check before evaluating any, and one foreign tenant
  refuses the whole call (#2745).
