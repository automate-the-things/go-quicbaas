### Fixed

- Deleting a tenant or a user who holds a passkey no longer fails. The passkeys are revoked as a step of the deletion, once the caller has been allowed the deletion itself (`tenants:delete`, or `users:delete`), and no longer ask the caller for permission on the user or passkey records. A passkey that cannot be revoked still stops the deletion. A custom role needs no further permission (#2833).
