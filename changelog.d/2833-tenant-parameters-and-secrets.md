### Changed

- Breaking: parameters and secrets are kept in the store of the tenant they belong to, and platform secrets in the system tenant's store. Parameters and secrets written by an earlier version are not read, and there is no migration for them. Before the upgrade, read out the ones you need; after it, store them again, platform secrets that the configuration refers to included. `EnsureSecret` generates a new value at a path that was not stored again (#2833).
- A caller needs only the parameter or secrets permission of the call, and no longer a go-qrdb key-value permission (#2833).

### Fixed

- A parameters or secrets call without an authenticated caller is refused as unauthorized before a store is opened. This includes a secrets call made through the embedded client, which must carry an identity also for a platform secret (#2833).
- The node's own background work reads and writes the credentials of the pooled provider accounts (#2833).
- A sealed tenant's parameters and secrets are refused while it is sealed, and never read from or written to the shared store (#2833).
