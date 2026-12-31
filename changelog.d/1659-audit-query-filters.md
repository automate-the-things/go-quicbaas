### Fixed

- `quicbaas iam audit query --event-type` filters by the event type. It was
  sent as the action. A name that is no event type is refused with the list
  of valid names (#1659).
- `quicbaas iam audit query --category` filters by the category. It was
  accepted and never sent. It takes `authentication`, `authorization`,
  `administration` and `security`; another name is refused with that list
  (#1659).
- `quicbaas iam audit query --outcome` accepts `denied` (#1659).
- `quicbaas iam audit query --event-type` accepts every event type the service
  records: `policy_change`, `mfa`, `session`, `tenant`, `application` and
  `key_use` were refused (#1659).
- `quicbaas iam audit query` refuses an empty `--event-type`, `--category` or
  `--outcome`. It ran the query without that filter (#1659).
- The gRPC audit query answers `InvalidArgument` for an offset below zero, a
  limit below zero and a limit above 1000 (#1659).
- An audit event recorded through the Go SDK over REST or gRPC carries its
  category (#1659).

### Added

- The Go SDK has the audit event type `AuditEventTypeKeyUse`, `key_use`
  (#1659).
- The Go SDK's `AuditFilter` has `Categories`, the audit service's category
  names. The embedded transport filters by them and refuses another name
  (#1659).
