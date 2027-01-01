### Added

- State backend: `tofu force-unlock` releases a stuck lock. An `UNLOCK` with an empty body releases the lock the state holds, whoever took it, for a caller of the state's tenant with `objstore:put`; with no lock held it answers 409 (#3548).
