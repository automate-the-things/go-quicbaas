### Added

- A container unit gets the volumes it claims: they are attached before its
  container is created and released after it is removed. A broker unit gets
  exactly the host devices its container names. A unit with a writable root, a
  device outside the broker class, or a volume the node cannot attach is
  refused. A dead container that a killed agent left in the way of its unit's
  next launch is removed (#3366).
