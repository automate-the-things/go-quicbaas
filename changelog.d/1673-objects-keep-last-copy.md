### Fixed

- **Archive fails when the archive copy was not written (go-quicbaas#4207).**
  `ArchiveObject` now returns an error, and keeps the object active with its
  primary blob, when the copy on the archive store could not be written,
  recorded or found.
- **An object archived without its primary stays readable (go-quicbaas#4208).**
  Archiving with the primary deleted makes the archive copy the primary, so the
  object can still be read and restored. `RestoreObject` returns an error
  instead of reporting a restore that did not happen.
- **Migrate never deletes the only copy (go-quicbaas#4209).** Migrating an
  object to the backend that already holds its primary changes nothing, and the
  source blob is deleted only after the catalog has dropped its location.
- **Repair and replicate refuse a bad source (go-quicbaas#4210).** A source
  that cannot be read in full is never copied, and a repair refuses a source
  whose bytes do not match the recorded size and checksum. A repair that could
  not write a location now reports it as a failure.
- **Deleting a backend no longer drops objects it claims to migrate
  (go-quicbaas#4211).** A caller who used `migrate_to` on a backend with objects
  now gets an unimplemented error, the backend stays registered, and the objects
  must be migrated first.
