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
  fails, or no audit logger is configured, nothing is stored. The first
  record has outcome `pending`; a second record naming it in
  `resolves_event_id` states the confirmed outcome (#3060).
- A grant whose store failed without proof that nothing was written (a
  timeout, a cancellation, a lost acknowledgement) is not recorded as
  failed: its record stays `pending`, and the error is not answered as
  retryable (#3060).
- The gRPC audit and streaming service calls no longer return the text of an
  upstream status whose code describes the server, nor the text around a
  wrapped context error or status. A lost shard leader is answered as
  unavailable, as REST does (#3060).
- The Go SDK reads the audit outcome `pending` as `AuditOutcomePending`
  instead of as a success (#3060).
- `quicbaas iam audit query --outcome` accepts `pending` (#3060).
