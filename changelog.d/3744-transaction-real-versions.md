### Changed

- A `Transaction` reply now reports each committed put's real per-key
  version, read from go-qrdb at the transaction's own commit revision, and the
  REST reply carries the commit `revision` and each operation's `version` and
  `error`, as the gRPC reply already did. A delete reports version 0; a version
  that cannot be read is 0, with the reason in that operation's `error` (the
  write has still committed) (#3744).
