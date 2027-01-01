### Fixed

- **Looking up a user by email or username over REST and HTTP/3 returns that
  user (go-quicbaas#1657).** The server ignored the `email` and `username`
  filters of the user list, and the Go SDK returned an empty user without an
  error. An absent user is now reported as not found.
