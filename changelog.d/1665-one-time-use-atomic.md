### Fixed

- One-time use of OAuth2 authorization codes and federation login states is
  enforced atomically: each is taken by one guarded delete that succeeds
  once, so of concurrent requests with one code or state exactly one is
  accepted. A store without a guarded delete refuses the take, and a login
  state that cannot be consumed now refuses the callback (#1665).
