# Backup & Restore — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/backup-restore/`.

## Components

| Component | Location | Role |
|---|---|---|
| CLI `quicbaas backup` | `cmd/quicbaas/backup.go` | Verbs `create`, `list`, `restore`, `delete`, `verify`, `status`; see [cli.md](cli.md). |
| SDK backup client | `sdk/go/client/backup` | Create, list, restore, delete and verify over every SDK transport; see [api.md](api.md). |
| API servers | `pkg/api/rest`, `pkg/api/grpc`, `pkg/api/mcp` | Authorise and call the backup service. |
| Backup service | `pkg/service/quicbaas.go` (`backupService`) | Maps requests onto the manager; returns `ErrNotImplemented` when no manager runs. |
| Backup manager | `pkg/backup` (`BackupManager`) | Snapshot, pipeline, object store, scheduler, retention, metrics. |
| Live store adapter | `pkg/server/backup_live_storage.go` | The data the manager reads and writes: the embedded qrdb node's platform shard. |
| Backup object store | `pkg/backup` (`NewStorageBackend`) | Where backups are kept, through go-qrdb's object-storage engine. |

The server starts the manager in `startBackupManager` (`pkg/server/lifecycle.go`)
when `backup.enabled` is true. The configuration keys are in
[cli.md](cli.md#server-configuration); the package contract is in
[engineering.md](engineering.md).

go-qrdb's own backup service (`qrdb.v1`) is a different feature, documented in
[go-qrdb's backup pages](https://github.com/automate-the-things/go-qrdb/blob/main/docs/backup-restore/architecture.md).
QuicBaaS's own backup manager, targets and snapshot format are a parallel
implementation that [SPEC](../SPEC.md) row `backup-restore` plans to remove.

## Create

1. The service takes the backup type from the request's `Name`: `incremental`
   gives an incremental backup, any other name a full one. The gRPC server
   sets that name from the request's `backup_type`; the SDK's gRPC and Unix
   transports send no type, so they always ask for a full backup. Compression, encryption and the object
   store come from the node's configuration, not from the request.
2. The manager names the backup `backup-<uuid>` and iterates every key of the
   store into one snapshot of length-prefixed key/value records. The server
   passes no raft node, so there is one snapshot, shard `0`, with Raft index
   and term `0`. With a raft node the manager makes one snapshot per shard the
   node reports and records each shard's Raft index and term, or `0` for
   both when it cannot read them.
3. Each snapshot gets a SHA-256 checksum over its records.
4. The whole `Backup` value is JSON-encoded, compressed (`none`, `gzip` or
   `zstd`), then encrypted (`none` or `aes-256-gcm`). The stored object is
   `encrypt(compress(json))`.
5. A SHA-256 checksum over the stored object is set on the backup, and two
   objects are written: `<prefix>/<id>/data` and `<prefix>/<id>/metadata.json`.
   The metadata copy keeps each shard's ID, index, term, checksum and size but
   not its data. If the metadata write fails the data object is deleted.

An incremental backup is a label only: every backup holds the whole store,
and `BaseBackupID` is never set.

## Restore

1. The manager reads both objects. When `VerifyChecksum` is set it checks the
   stored object's checksum, then each shard's.
2. It decrypts with the node's `EncryptionKey`, decompresses and decodes.
3. It writes the records of every shard (or of `TargetShards`) back, skipping
   keys that exist when `SkipExisting` is set. It deletes nothing, so keys
   written after the backup remain.
4. The live store adapter writes through `WriteBatch` in chunks of at most 512
   records or 2 MiB, one Raft proposal each.

The service always restores with `VerifyChecksum` true and `SkipExisting`
false; a point-in-time value in the request is not applied.

## Verify

`VerifyBackup` repeats the restore pipeline without writing: it checks the
object checksum, decrypts, decompresses, decodes and checks every shard
checksum. It returns `Valid`, `ChecksumValid` and one message per failure in
`Errors`.

## Backup destination

`backupDestination` (`pkg/server/backup_destination.go`) chooses the object
store and hands it every configured setting. `backup.storage_backend` is a
store type, with its settings in `backup.storage_config`, or the name of an
entry of `object_storage.backends`, whose own `config` is then used. The two
are not combined: `storage_config` next to a named backend stops the start.
`local` is the default and is always the type, never a named backend.

| Type | Required settings |
|---|---|
| `local` | None; `path` defaults to `backup.work_dir`, or to `backups` under the data directory. |
| `s3` | `bucket`, `region`; `access_key` and `secret_key` together, or neither to use the AWS credential chain. |
| `minio` | `endpoint`, `bucket`, `access_key`, `secret_key`. |
| `gcs` | `bucket`; the credentials are the Application Default Credentials. To use a key file, set `GOOGLE_APPLICATION_CREDENTIALS` in the daemon's environment. |
| `azure` | `container`, `account_name`, `account_key`. |

`access_key_id` and `secret_access_key` are accepted for `access_key` and
`secret_key`. `prefix` is optional for every type and defaults to `backups`.
When backups are enabled and a required setting is missing, the daemon does
not start, and the error names the key, for example
`backup.storage_config.bucket`.

```yaml
backup:
  enabled: true
  storage_backend: s3
  storage_config:
    bucket: my-quicbaas-backups
    region: us-east-1
    access_key: ${AWS_ACCESS_KEY_ID}
    secret_key: ${AWS_SECRET_ACCESS_KEY}
```

The daemon does not expand `${NAME}` in the configuration file: here it stands
for a value your deployment tooling writes into the file. Keep that file
readable only by the daemon.

`backup.default_encryption` is `none` or `aes-256-gcm`; an empty value is
`none`. Any other value stops the start, and the error lists the valid ones.

## Stored layout

```
<prefix>/                 # backups on the server
└── backup-<uuid>/
    ├── data              # encrypt(compress(JSON Backup))
    └── metadata.json     # Backup without shard data
```

`metadata.json` fields: `id`, `type`, `timestamp`, `shards` (per shard
`shard_id`, `index`, `term`, `checksum`, `size`), `metadata` (`version`,
`node_id`, `cluster_id`, `num_keys`, `num_shards`, `duration`,
`storage_backend`, `tags`), `checksum`, `size`, `compression`, `encryption`,
and `base_backup_id` when set. The manager sets `version`, `num_shards` and
`storage_backend`; `node_id`, `cluster_id` and `num_keys` stay zero, and
`duration` is set only after the metadata is written.

## Scheduler and retention

`pkg/backup` has a cron scheduler (`robfig/cron` with an optional seconds
field and descriptors such as `@daily`) and a retention policy that deletes by
`MaxBackups` and `MaxAge`; `KeepDaily`, `KeepWeekly` and `KeepMonthly` are not
applied. Both run only when `Config.Schedule` is set and enabled. The server
never sets it, so a node takes backups only on request; see
[user.md](user.md) for scheduling backups with cron.

## Metrics

The manager registers these under `quicbaas_backup_`: `backups_total`,
`restores_total`, `backup_duration_seconds`, `restore_duration_seconds`,
`backup_size_bytes`, `backup_errors_total`, `restore_errors_total`,
`active_backups`, `last_backup_timestamp_seconds`, `scheduled_backups_total`,
`scheduled_backup_errors_total`, `retention_executions_total`.

## Troubleshooting

| Symptom | Cause | Action |
|---|---|---|
| `backup store unavailable: no qrdb node is running` | The embedded qrdb node has not started. | Wait for the node, then retry. |
| Every backup call returns not implemented | `backup.enabled` is false. | Set it to `true` and restart the node. |
| The server does not start with `backup.enabled` true | The backup manager could not start, for example because a required destination setting is missing, the key is not 32 bytes long or the object store could not be opened. | Read the start-up error and correct the `backup` section. |
| Backups are not encrypted | `aes-256-gcm` is set without `backup.encryption_key`; the server logs a warning and turns encryption off. | Set a 32-byte key (base64 or raw). |
| Restore fails to decrypt | The node's key differs from the one the backup was made with. | Restore on a node with the original key. |
| Checksum mismatch on restore or verify | The stored object changed. | Use another backup. |
| Backup times out | The caller's own timeout ended the request. `backup.timeout` applies to scheduled backups only, and a server runs none. | Raise the client's timeout. |
