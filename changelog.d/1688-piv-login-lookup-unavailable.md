### Fixed

- The REST PIV login answers 503 `temporarily_unavailable` when the user
  lookup fails. Before, it answered 401 as if no user matched the
  certificate, which it still does when none does (#1688).
