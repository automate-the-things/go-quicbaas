### Fixed

- A remote backend is published only if the fleet node's registration is
  still the current one once the backend is built; a key change during the
  build no longer publishes a backend pinned to the superseded key (#1677).
- A spawn whose node binding was superseded and that finds no other node
  fails with a typed error and never runs on a local backend of the same name
  (#1677).
- A spawn whose remote backend was retired before its call was sent retries
  without a second admission on its node, and the close that cleans it up
  finds the node by tenant, node identity and session host only (#1677).
- A refused fleet enrolment restores the node's earlier credentials even when
  the request was cancelled or a write landed but reported an error (#1677).
- Enrolments of one fleet node are serialised across control-plane replicas:
  a second enrolment meanwhile gets 503 with Retry-After, and a refused
  enrolment's rollback never overwrites another replica's credentials
  (#1677).
