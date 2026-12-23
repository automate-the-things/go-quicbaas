### Fixed

- A refused re-enrolment of a fleet node restores the credentials the node
  held before it (#3747).
- A remote backend built for an older registration of a fleet node no longer
  replaces the backend of a newer registration (#3747).
- A retired remote backend admits no new operation (#3747).
- Each remote backend resolution reports only the error of its own resolver
  call (#3747).
- A session pinned to a fleet node keeps its host error when the node is
  unusable (#3747).
- A refused enrolment removes a principal it created, restores an existing
  principal's whole record in the verified tenant, and never undoes the
  credentials of a concurrent enrolment that won (#3756).
- A remote backend is published only while its registration is still the
  node's current one; a superseded binding selects a node again with the
  original constraints, or is refused (#3756).
- Spawn, Status, Infer, Exec and ListModels refused by a retired remote
  backend resolve again on the same pin and placement, and a session's
  compensating close still reaches its node after the backend is retired
  (#3756).
