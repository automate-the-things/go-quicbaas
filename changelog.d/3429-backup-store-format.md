### Breaking

These take effect with the go-qrdb v0.58.7-alpha pin (#1389), whose
object-storage engine stores backups in its layout version 2 (#3429),
and with file-only backup credentials (#3428):

- Backup stores written before this release, in the go-objstore layout
  (`<path>/<key>` plus a `.metadata.json` sidecar), cannot be opened, and
  there is no migration. Opening one fails with an error that names the
  missing `qrdb-objstore-format` marker and says there is no migration;
  no store is returned.
- Object-store credentials are supplied by file only: each is a path to an
  owner-only (0600) file. A credential given in the storage settings is
  refused (#3428).
