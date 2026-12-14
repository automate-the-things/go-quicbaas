### Added

- `server.WithPermissions` (re-exported from `sdk/go` with
  `PermissionDeclaration` and the `PermissionScope*` reaches) declares an
  embedding application's own permission vocabulary, such as `device:read`:
  each permission's tenancy reach and its default built-in role grants
  (admin, operator, user, auditor). `NewServer` validates and registers the
  declarations before any built-in role is seeded or reconciled, so IAM PEP
  Check on every transport, embedded included, decides them by the caller's
  roles instead of refusing them as undeclared. A malformed or wildcard
  permission, an invalid scope, an unknown or Security Officer role, and a
  permission another author already registered are refused with typed errors
  (#2856).
