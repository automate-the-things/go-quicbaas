### Security

- The MCP tools `quicbaas_pep_check` and `quicbaas_pep_check_batch` now
  answer a policy check only for the caller's own tenant, as gRPC does: a
  `tenant_id` that names another tenant, or the system tenant, is refused
  with a forbidden error, for a system-tenant caller too. A batch resolves
  the tenant of every check before evaluating any, and one foreign tenant
  refuses the whole call (#2745).
- The REST PEP checks (`/api/v1/iam/check` and its batch routes) now answer
  only for the caller's own tenant, as gRPC does: a `subject.tenant_id` or
  `subject.tenant` that names another tenant, or the system tenant, is
  refused with 403, for a system-tenant caller too, and one such check
  refuses the whole batch. A check that names no tenant is answered for the
  caller's own. A service that checks for several tenants needs a
  credential of each tenant, as over gRPC (#2745).
