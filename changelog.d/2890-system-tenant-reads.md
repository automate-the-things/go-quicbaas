### Security

- A system-tenant caller that names another tenant in the URL is refused that tenant's data with 403: reads, policy evaluations and responses carrying second-factor secrets are refused, while allowlisted administrative writes (create, update, delete of that tenant's records) are still authorized in the named tenant (#2890).
