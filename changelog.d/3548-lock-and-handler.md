### Added

- `pkg/statebackend`: the OpenTofu http state backend library, a handler that stores state through the object-storage service and takes, holds and releases its lock as a compare-and-swap record, answering 423 with the holder's lock info (#3548).

### Changed

- Object storage: a state key counts as one in its tenant-qualified form too, and replicating or migrating a state is refused outside the state backend, like its other writes (#3548).
- `pkg/statebackend`: a POST or DELETE re-checks its write guard just before it writes, and one whose guard expired or passed to another request writes nothing and answers 503 (#3548).
- `pkg/statebackend`: taking the write guard ends 30 seconds after it starts, store calls and retries included, with 503 (#3548).
- Object storage: deleting an object removes its catalog entry before its blobs, so a delete cut short leaves no catalog entry for a missing blob (#3548).
- `pkg/statebackend`: releasing the write guard is bounded at 5 seconds; a store that does not answer leaves the guard to expire instead of holding the request (#3759).
- Object storage: a caller may attach a commit check that runs after a put's blob is written and just before the catalog changes; the state backend fences its write guard there, so a POST or DELETE whose guard was lost mid-write commits nothing (#3759).
- Catalog replication: a replica is attached only when the object it was copied from is still the entry's primary; one copied from an object overwritten meanwhile is discarded, so a state overwrite cannot leave an outdated replica on its new entry (#3759).
- `pkg/statebackend`: `NewHandler` takes the object service's catalog KV (`Config.CatalogKV`) in place of a lock store and keeps the locks and write guards there; a LOCK or UNLOCK whose write guard was lost changes no lock record and answers 503 (#3548).
- Object storage: a put whose catalog commit fails with an unknown outcome keeps its blob; only a failed commit expectation discards it, since a transaction whose answer was lost can still commit (#3548).
- Standalone catalog: a write waiting for the catalog batch lock returns when its context ends instead of waiting for a stalled holder, and a cancelled wait leaves no goroutine behind (#3548).
- Standalone catalog: without the qrdb transaction plane, the batch fallback refuses a transaction on a record kept beside the catalog (the state backend's write guards and locks, and catalog writes conditional on them), since its batch cannot carry their condition; the state backend then answers 503 (#3548).
