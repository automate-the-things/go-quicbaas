### Security

- An allow from the PEP `Check` no longer tells a tenant caller the names of another tenant's policies. When a system-tenant (platform-wide) ABAC policy, or another tenant's policy, grants the request, `matched_policy` reads `(system tenant policy)` or `(another tenant's policy)` and `matched_rule` is empty; a caller still sees the names of its own tenant's policies, and a system-tenant caller sees every name. The caller is the request's authenticated identity, not the subject the check names, so naming a system-tenant subject in a REST or MCP check discloses nothing (#2944).
