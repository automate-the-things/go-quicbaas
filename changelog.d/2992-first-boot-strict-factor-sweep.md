### Security

- A re-entered first boot revokes the admin's superseded certificate login
  factors only from a complete, strict enumeration of the admin's factors. When
  a factor cannot be read, or the factor store has no strict enumeration, the
  boot stops before the super-admin grant with
  `CertLoginFactorEnumerationError` and does not skip the unreadable factor,
  which could otherwise log in again later. The enumeration runs before the
  re-entry changes any credential, so a failed enumeration leaves the admin's
  bound certificate and its login factor as they were. A re-entry without a
  certificate authority refuses the grant while an earlier boot's certificate
  recovery is pending: the admin is bound to a certificate and a strict
  enumeration fails or finds another first-boot certificate login factor still
  active. go-qrdb has no strict enumeration yet, so a CA-backed re-entry on the
  embedded node stops there until it ships one. The boot that creates the
  admin, and a deployment that never issued a certificate, are unaffected
  (#2992).
