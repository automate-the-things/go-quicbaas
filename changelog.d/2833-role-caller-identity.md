### Changed

- A role create or update now reaches go-qrdb as the user who makes it, so go-qrdb decides it by that user's own permissions. It is refused in another tenant, and it is refused when the role would grant a permission the user does not hold: a tenant administrator, who holds no key-value permission, cannot create a role that grants one (#2833).
- The REST role routes ask the role permissions: `roles:list` to list, `roles:read` to read one, `roles:create` to create and to reconcile the built-in roles, `roles:update` to update. They asked `tenants:read` and `tenants:create` before. An operator's custom role that manages roles needs these permissions, and every permission the roles it writes will grant. Deleting a role still asks `tenants:delete` (#2833).
- A role write that go-qrdb refuses for the caller's permissions answers 403 (permission denied) instead of 500 (#2833).
