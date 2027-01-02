### Added

- The records of the volume service (#4335): a volume and, beside it, its one
  attachment, both in the tenant's own store. The tenant comes from the
  caller's verified identity, and of two writers at one time exactly one gets
  the attachment. A volume names its cipher, which go-xkms checks, and its
  integrity mode; an empty one is refused. No service is served yet.
- The permissions `volumes:create`, `volumes:read`, `volumes:list`,
  `volumes:grow`, `volumes:delete`, `volumes:attach`, `volumes:detach`,
  `volumes:fence` and `volumes:move` (#4335). No built-in role holds them.
