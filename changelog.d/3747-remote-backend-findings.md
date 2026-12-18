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
