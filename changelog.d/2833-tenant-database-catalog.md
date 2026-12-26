### Changed

- **Breaking:** a tenant database is recorded in the catalog in the node's
  replicated store, and the record of a tenant isolated in a store of its own
  is kept in that store. A restarted server opens the databases the catalog
  records. A database created by an earlier version has its record beside its
  data and is not opened: remove its directory and create it again. While the
  node serves no data plane, database calls are refused as unavailable.
  (#2833)
