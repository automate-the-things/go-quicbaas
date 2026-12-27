### Added

- **The writer-class record and its one-manager check (go-quicbaas#3525).**
  `pkg/writerclass` adds the record every stored object will carry (class
  `seed`, `api`, `descriptor` or `controller`, and an owner for
  `controller`), the check that refuses a write from another manager with a
  typed `RefusedError`, and the context helpers a writing code path sets its
  class with; `sdk/go` re-exports the record and the refusal.
