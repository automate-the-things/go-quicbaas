### Fixed

- **A failed key lookup is no longer "not found" in key safety, export and
  unwrap (go-quicbaas#1654).** Setting or clearing key safety limits, key
  export and key unwrap now return the failure's own error code. An unwrap
  stops when it cannot tell whether the target key exists, where it went on
  before.
