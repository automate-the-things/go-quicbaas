### Fixed

- SDLC `Onboard` holds the project's bind lease, as Bind and Unbind do, and reads the binding under it. A concurrent Unbind or rebind is refused with `BindInProgressError` while the lease is held, and an Onboard whose lease went stale stops before it provisions or writes, so an unbound project stays unbound and a newer binding is never overwritten (#3146).
