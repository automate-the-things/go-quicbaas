### Fixed

- The documentation of `TenantBarrierServicer.TenantBarrierInit` and of the Go
  SDK's `QRDBTenantBarrierInitResponse` no longer says that a Shamir init
  returns the shares: the answer carries the threshold and the share counts but
  no share, each share is sealed to one of the tenant's enrolled Security
  Officers, and each officer claims their own share (#4634).
