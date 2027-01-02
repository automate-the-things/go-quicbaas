### Fixed

- A PIV invite activation checks the certificate in the tenant it logs in to
  over direct mTLS, resolved by qrdb's certificate-to-tenant rule under the
  daemon's `iam.spiffe_trust_domain`. A certificate the rule refuses
  (`PIVCertTenantRefusedError`) or one that names a tenant other than the
  invite's (`PIVCertTenantMismatchError`) is refused as invalid input before
  anything is written, so the invite stays usable. A certificate that names
  no tenant has its common name checked in the invite's tenant and in the
  system tenant (#3152).
