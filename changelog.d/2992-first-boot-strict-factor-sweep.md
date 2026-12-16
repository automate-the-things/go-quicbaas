### Security

- A re-entered first boot revokes the admin's superseded certificate login
  factors only from a complete, strict enumeration of the admin's factors. When
  a factor cannot be read, or the factor store has no strict enumeration, the
  boot stops before the super-admin grant with
  `CertLoginFactorEnumerationError` and does not skip the unreadable factor,
  which could otherwise log in again later. go-qrdb has no strict enumeration
  yet, so a CA-backed re-entry on the embedded node stops there until it ships
  one. The boot that creates the admin is unaffected (#2992).
