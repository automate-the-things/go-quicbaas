### Fixed

- One-time use of OAuth2 authorization codes and federation login states is
  enforced atomically: each is taken by one guarded delete that succeeds
  once, so of concurrent requests with one code or state exactly one is
  accepted. A store without a guarded delete refuses the take and refuses to
  issue an authorization code, and a login state that cannot be consumed
  refuses the callback with a server error whose cause is logged, not echoed
  to the caller (#1665).
