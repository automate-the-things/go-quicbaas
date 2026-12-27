# Backup & Restore — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/backup-restore/`.

## What is backed up

The server builds the backup manager (`pkg/backup`) on `backupLiveStorage`
(`pkg/server/backup_live_storage.go`), an `interfaces.Storage` over the
embedded qrdb node's platform shard (`qbshards.PlatformShardID`, raw keys, so
tenant-routed keys under their prefixes are included). The adapter resolves
the node's key/value store on every call, so the manager can start before the
node. With no qrdb node it returns `BackupStoreUnavailableError`
(`backup store unavailable: no qrdb node is running`).

The server passes a nil raft node, so `CreateBackup` takes one whole-store
snapshot as shard `wholeStoreShardID` (0), `NumShards` 1, with zero Raft index
and term. With a raft node the manager snapshots each shard the node reports.
`RestoreBackup` writes the records back through the adapter's `WriteBatch`
(chunks of at most 512 records or 2 MiB, one Raft proposal each), honours
`RestoreOptions.SkipExisting`, and deletes nothing, so keys created after the
backup remain. `Compact`, `Flush` and `Close` on the adapter are no-ops: the
node owns its storage.

go-qrdb's own `qrdb.v1` backup service is separate: the server's proxy
(`pkg/server/qrdb_backup_servicer.go`) refuses `CreateBackup` because no
QuicBaaS node configures a durable sink for it.

## Exported surface — `pkg/backup`

| Symbol | Contract |
|---|---|
| `NewBackupManager(config, storage, raft, log)` | `config`, `storage` and `log` are required; `raft` may be nil. Runs `Config.Validate` and `WithDefaults`, creates `WorkDir` (mode `0750`), opens the store with `NewStorageBackend`, and starts the cron scheduler when `Config.Schedule.Enabled`. |
| `(*BackupManager).CreateBackup(ctx, BackupType)` | `BackupTypeFull` or `BackupTypeIncremental`; compression and encryption come from the config. |
| `(*BackupManager).RestoreBackup(ctx, id, *RestoreOptions)` | `VerifyChecksum`, `TargetShards`, `SkipExisting`. |
| `(*BackupManager).VerifyBackup(ctx, id)` | Returns `*VerificationResult` (`Valid`, `ChecksumValid`, `Message`, `Errors`). |
| `(*BackupManager).ListBackups(ctx, limit)`, `DeleteBackup(ctx, id)` | — |
| `(*BackupManager).ApplyRetentionPolicy(ctx)` | Applies `Schedule.RetentionPolicy` by `MaxBackups` and `MaxAge`; the `Keep*` fields are not applied. |
| `StopScheduledBackups`, `GetNextScheduledBackup`, `IsSchedulerRunning`, `Close` | Scheduler control and shutdown. |
| `ValidateBackupID`, `ValidateBackupPrefix` | Reject IDs and prefixes that could leave the backup directory. |
| `NewStorageBackend(*Config)` | Opens the backup object store through go-qrdb's object-storage engine. |
| `NewCompressor`, `NewEncryptor`, `NewAES256GCMEncryptor`, `ComputeChecksum`, `VerifyChecksum`, `NewLocalStorage` | Pipeline parts. |

Constants: `CompressionNone`, `CompressionGzip`, `CompressionZstd`;
`EncryptionNone`, `EncryptionAES256GCM` (`aes-256-gcm`).

`Config` fields: `StorageBackend`, `StorageConfig`, `DefaultCompression`
(default `zstd`), `DefaultEncryption` (default `none`), `EncryptionKey` (32
bytes for AES-256-GCM), `Schedule` (`*ScheduleConfig`: `Enabled`,
`CronExpression`, `BackupType`, `RetentionPolicy` with `MaxBackups`, `MaxAge`,
`KeepDaily`, `KeepWeekly`, `KeepMonthly`), `WorkDir` (default
`/tmp/quicbaas-backups`), `Timeout` (default 30 minutes; applied to
scheduled backups only).

The server (`startBackupManager` in `pkg/server/lifecycle.go`) fills `Config`
from the `backup` configuration section and never sets `Schedule`, so a
server runs no scheduled backups. When the manager cannot start, the server
does not start.

`backupDestination` (`pkg/server/backup_destination.go`) gives it the store
type and `StorageConfig`:

- every setting of `backup.storage_config` when `backup.storage_backend` is a
  store type, or every setting of the `config` of the `object_storage.backends`
  entry it names: bucket or container, region, endpoint, credentials and any
  other key. `storage_config` next to a named entry is refused. `local` is
  always the type, never an entry;
- `prefix`, `backups` when it is not set;
- `path`, for the type `local` without `storage_config.path`: `backup.work_dir`,
  or `<storage.data_dir>/backups`;
- `use_ssl`, `use_path_style` and `force_path_style` as `true` or `false`,
  because a YAML boolean loads as `1` or `0`.

A missing required setting is an `api.NewRequiredFieldError` that names the key;
no error of `backupDestination` holds the value of a setting. An unknown
`backup.default_encryption` is an `api.NewUnsupportedValueError`. Both stop the
start.
The configuration keys and the settings each type requires are listed in
[cli.md](cli.md#server-configuration).

## Storage backends

`NewStorageBackend` accepts `local`, `s3`, `minio`, `gcs`, `azure` and `mock`
(tests). A provider not compiled into the build is refused as unsupported.
Before opening the store it maps snake-case keys to the storage library's
keys: `access_key`/`access_key_id`, `secret_key`/`secret_access_key`,
`use_ssl`, `use_path_style`/`force_path_style`, `account_name`,
`account_key`, `container`/`container_name`. It then refuses:

- for `s3` and `minio`, a `session_token`, `aws_session_token` or
  `sessionToken` next to static keys. For `s3` without static keys the
  environment credential chain is used; `minio` always needs static keys;
- for `s3` and `minio`, a `use_ssl` that is not a boolean, and an endpoint
  whose scheme contradicts an explicit `use_ssl`. A bare endpoint gets
  `http://` only when `use_ssl` is `false`;
- for `azure`, `connection_string`, `connectionString`, `sas_token` and
  `sasToken`: only account name and key are read.

## Errors

`pkg/backup/errors.go`: `SchedulerError`, `BackupExecutionError`,
`RetentionPolicyError`, `ManagerClosedError`, `InvalidConfigError`,
`UnsupportedCompressionError`, `NonceWriteError`, `NonceGenerateError`,
`NonceTooShortError`, `InvalidBackupIDError`, `InvalidBackupPrefixError`,
`BackupPathError`. The service (`pkg/service/quicbaas.go`) maps `InvalidBackupIDError` on
restore, delete and verify to `ErrInvalidInput` and other manager failures to
`ErrInternal`; with no backup manager every backup call returns
`ErrNotImplemented`.

## Tests

- Unit tests: `pkg/backup`; `pkg/server` (`backup_live_storage_test.go`,
  `backup_storage_adapter_test.go`, `backup_sdk_roundtrip_test.go`,
  `backup_destination_test.go`, `backup_destination_start_test.go`,
  `qrdb_backup_servicer_test.go`); `cmd/quicbaas` (`backup_test.go`,
  `backup_storage_test.go`, `factories_mcp_backup_test.go`,
  `factories_mcp_backup_methods_test.go`).
- `pkg/backup` tests under the `integration` tag, and per-provider tests under
  `awss3`, `azureblob`, `gcpstorage` and `minio`.
- `make integration-test-backup` runs the multi-backend integration tests.
