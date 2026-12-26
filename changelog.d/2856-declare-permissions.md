### Added

- `sdk/go`: `DeclarePermissions` lets a consumer declare its own permission
  vocabulary: each permission is registered with a tenancy scope
  (`PermissionScopeSelf`, `PermissionScopeCross` or
  `PermissionScopeTenantOnly`) and, optionally, granted by default to
  built-in roles. A declared permission is evaluated by PEP Check on every
  transport, the embedded one included, instead of being denied as
  undeclared. A permission the platform already declares, a wildcard, a
  scope change, or a default grant to the Security Officer role is refused,
  and a refused declaration registers nothing (#2856).
