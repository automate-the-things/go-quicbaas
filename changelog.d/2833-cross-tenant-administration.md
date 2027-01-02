### Fixed

- A system administrator can read and delete another tenant's applications, policies and identity providers over REST with the `tenants:read:cross` and `tenants:delete:cross` permissions it holds. The routes of the tenant's users, roles, sessions and data are not opened by these permissions (#2833).
