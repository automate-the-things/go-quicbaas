### Changed

- Audit log signatures use only the `quicbaas-audit-sig-v2` encoding.
  `VerifySignature` does not verify the earlier pipe-separated (v1) format:
  a log signed before the change reports unverified. No migration is
  carried; logs signed in the old format are wiped with their install
  (#3060).

### Fixed

- The gRPC `AuditService` methods `RecordAuditEvent` and `QueryAuditEvents`
  no longer return the audit sink's internal error text. A server-class
  error answers its status code with "the request could not be completed",
  as REST does, and the cause goes to the server log (#3060).
- An admin role assignment (`CreateAssignment`) and an impersonation session
  (`StartImpersonation`) are now stored only after their audit record is
  written, so neither can be used before it is recorded. If the audit write
  fails, nothing is stored. If the store fails after the record, a failure
  record naming the same resource corrects it (#3060).
