### Fixed

- The Go SDK's `SessionClient.RevokeOthers` works over REST: the transport
  accepts the method and sends the session to keep, where the call used to
  end as unimplemented. A request without `keep_session_id` is refused
  before it is sent (#1657).
