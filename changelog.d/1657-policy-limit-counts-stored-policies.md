### Fixed

- A tenant's policy limit (`MaxPolicies`) now holds: a policy create is
  checked against the number of policies the tenant stores, counted under
  the policy engine's lock, instead of against a usage counter that no
  policy write updated, which let every create through. A create whose
  tenant's policies cannot be counted is refused with the store's error
  (#1657).
