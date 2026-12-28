### Fixed

- The admin a tenant is provisioned with can now initialize the tenant's
  barrier (#2833). Provisioning with an admin CSR pins the key in that CSR as
  the one that may sign the barrier's first init. Before, no key was pinned and
  every signed init was refused. A provision whose key cannot be pinned fails
  and is rolled back, and a tenant that has a pinned key refuses an admin CSR
  with another key. Provision a tenant from an earlier release again with the
  same admin username to pin its admin's key.
