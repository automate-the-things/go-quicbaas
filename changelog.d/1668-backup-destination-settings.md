### Added

- `backup.storage_config` holds the settings of the backup store when `backup.storage_backend` is a type (`local`, `s3`, `minio`, `gcs`, `azure`) (#1668).

### Fixed

- The daemon hands the backup store every setting configured for it: bucket, region, endpoint, credentials and the rest, from `backup.storage_config` or from the `object_storage.backends` entry that `backup.storage_backend` names. Before, a store got only a path and a prefix, so no cloud destination worked. When backups are enabled and a required setting is missing, the daemon does not start and the error names the key (#1668).
- A `backup.default_encryption` the daemon does not know stops the start with the list of valid values. Before, it was read as `none` (#1668).
