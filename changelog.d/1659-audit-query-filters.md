### Fixed

- `quicbaas iam audit query --event-type` filters by the event type. It was
  sent as the action. A name that is no event type is refused with the list
  of valid names (#1659).
- `quicbaas iam audit query --outcome` accepts `denied` (#1659).
- The gRPC audit query answers `InvalidArgument` for an offset below zero, a
  limit below zero and a limit above 1000 (#1659).

### Removed

- `quicbaas iam audit query --category`. The flag was accepted and never
  sent, so the result was not filtered (#1659).
