### Breaking

These take effect with the go-qrdb v0.59.1-alpha pin (#3433). Records an
earlier release stored in the form below are not migrated: opening one is
refused with a typed error, and the record is left as it is.

- Database records: go-qrdb lists databases in its replicated catalog and no
  longer reads the `meta.json` in a database's directory. A node whose data
  directory still holds one refuses to start with
  `database.UnmigratedDatabasesError`, which lists every such file. Export
  the data with the release that wrote it, then recreate the databases or
  start with a new data directory.
- Tenant data-encryption keyrings: each key version is stored wrapped by a
  key-encryption key. A keyring stored with plaintext keys is refused with
  `dek.LegacyKeyringFormatError` on every operation that reads it. Decrypt
  what it protects with the release that wrote it, then start with a new data
  directory, where the tenant's keyring is created again.
