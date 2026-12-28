### Fixed

- The documentation of `TenantBarrierServicer.TenantBarrierInit` no longer
  says that a Shamir init returns the shares: the answer carries the threshold
  and share counts only, the shares are sealed to the tenant's enrolled
  Security Officers, and each officer claims their own share (#4634).
