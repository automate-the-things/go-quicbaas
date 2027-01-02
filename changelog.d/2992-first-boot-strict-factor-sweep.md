### Security

- A re-entered first boot revokes the admin's superseded certificate login
  factors only from a complete, strict enumeration of the admin's factors. When
  a factor cannot be read, or the factor store has no strict enumeration, the
  boot stops before the super-admin grant with
  `CertLoginFactorEnumerationError` and does not skip the unreadable factor,
  which could otherwise log in again later. The enumeration runs before the
  re-entry changes any credential, so a failed enumeration leaves the admin's
  bound certificate and its login factor as they were. A re-entry without a
  certificate authority refuses the grant unless it can account for the admin's
  credentials: it refuses while another first-boot certificate login factor is
  active or the strict enumeration fails, also when the admin's certificate
  binding is empty, and it refuses a bound first-boot certificate that has no
  record of having been delivered. First boot writes that record after the
  bundle and before the banner and the grant, so an admin whose credential was
  delivered before the record existed needs one boot with the certificate
  authority. go-qrdb has no strict enumeration yet, so on the embedded node a
  re-entry with a certificate authority, and one without for an admin with any
  active login factor, stop there until it ships one. The boot that creates the
  admin, and a deployment that never issued a certificate, are unaffected
  (#2992).
