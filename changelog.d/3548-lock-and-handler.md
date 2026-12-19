### Added

- `pkg/statebackend`: the OpenTofu http state backend library, a handler that stores state through the object-storage service and takes, holds and releases its lock as a compare-and-swap record, answering 423 with the holder's lock info (#3548).
