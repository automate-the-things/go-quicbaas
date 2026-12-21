### Security

- An allow from the PEP `Check` no longer tells a tenant caller the names of another tenant's policies. When a system-tenant (platform-wide) ABAC policy, or another tenant's policy, grants the request, `matched_policy` reads `(system tenant policy)` or `(another tenant's policy)` and `matched_rule` is empty; a caller still sees the names of its own tenant's policies, and a system-tenant caller sees every name (#2944).
