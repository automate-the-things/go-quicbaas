# Backup & Restore — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/backup-restore/`.

The `quicbaas backup` verbs ask a running node to create, list, restore,
delete and verify backups. The node writes each backup with its own
configuration (see [Server configuration](#server-configuration)); the CLI
does not read or write backup files itself.

## Quick reference

```bash
quicbaas backup create my-backup
quicbaas backup list
quicbaas backup restore <backup-id>
quicbaas --transport grpc backup delete <backup-id> --yes
quicbaas --transport grpc backup verify <backup-id>
quicbaas --transport grpc backup status <backup-id>
```

## Transport

The global `--transport` flag (default `unix`; also `grpc`, `rest`, `quic`,
`mcp`, `embedded`) picks how the verbs reach the node.

| Verb | `grpc` | `rest`, `quic` | `unix` (default) | `mcp` |
|---|---|---|---|---|
| `create`, `list`, `restore` | yes | yes | yes | yes |
| `delete`, `verify`, `status` | yes | yes | `Unimplemented` | yes |

On `unix` the SDK's gRPC path carries only create, list and restore, so use
`--transport grpc` or `--transport rest` for the other verbs.

## Flags on every verb

| Flag | Type | Default | Description |
|---|---|---|---|
| `--output` | string | `table` | Output format (`json`, `yaml`, `table`, `raw`) |
| `--storage-type` | string | `local` | Storage backend (`local`, `s3`, `azure`, `gcs`, `minio`) |
| `--bucket` | string | — | S3, GCS or MinIO bucket name |
| `--region` | string | — | AWS region; `us-east-1` when neither the flag nor `AWS_REGION` / `AWS_DEFAULT_REGION` is set |
| `--endpoint` | string | — | Custom endpoint (S3-compatible, MinIO) |
| `--container` | string | — | Azure blob container |
| `--credentials-file` | string | `~/.quicbaas/backup-credentials.yaml` | Path to the credentials file |
| `--profile` | string | — | Named profile from the credentials file |

The CLI checks the storage flags and resolves credentials in this order: flags,
then environment variables, then the credentials file, then the cloud
provider's default chain. The environment variables it reads are:

| Backend | Variables |
|---|---|
| `s3` | `AWS_BUCKET`, `AWS_REGION`, `AWS_DEFAULT_REGION`, `AWS_ENDPOINT`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` |
| `azure` | `AZURE_STORAGE_CONTAINER`, `AZURE_STORAGE_ACCOUNT`, `AZURE_STORAGE_KEY`, `AZURE_STORAGE_CONNECTION_STRING` |
| `gcs` | `GCS_BUCKET`, `GOOGLE_CLOUD_BUCKET`, `GCS_PROJECT_ID`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_APPLICATION_CREDENTIALS` |
| `minio` | `MINIO_BUCKET`, `MINIO_ENDPOINT`, `MINIO_REGION`, `MINIO_ACCESS_KEY`, `MINIO_ROOT_USER`, `MINIO_SECRET_KEY`, `MINIO_ROOT_PASSWORD`, `MINIO_USE_SSL` |

The node does not use the storage flags: it writes to and reads from its own
configured backup store.

## Verbs

### backup create

```bash
quicbaas backup create <name> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--compression` | string | `zstd` | `none`, `gzip` or `zstd` |
| `--encryption` | string | `none` | `none` or `aes256` |
| `--encrypt-key` | string | — | Key for `aes256`; must be exactly 32 bytes |
| `--incremental` | bool | `false` | Ask for an incremental backup |
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Shown in the output |

The CLI rejects an unknown compression or encryption name, and `aes256`
without a 32-byte `--encrypt-key`. The node then creates the backup with its
configured compression and encryption, not the flags. `--incremental` reaches
the node only on `--transport grpc`; every other transport creates a full
backup.

```bash
quicbaas backup create nightly
quicbaas --transport grpc backup create nightly-incr --incremental
quicbaas backup create nightly --output json
```

### backup list

```bash
quicbaas backup list [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--limit` | int | `100` | Maximum number of backups to list |
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Shown in the output |

### backup restore

```bash
quicbaas backup restore <backup-id> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--point-in-time` | string | — | RFC 3339 timestamp; the CLI checks its format |
| `--verify` | bool | `true` | Verify the backup before restoring |
| `--skip-existing` | bool | `false` | Skip keys that already exist |
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Shown in the output |
| `--encrypt-key` | string | — | Key of an encrypted backup |

The node does not take these options from the request. It always verifies
checksums before restoring, overwrites keys that exist, and restores the whole
backup; `--point-in-time`, `--verify=false` and `--skip-existing` have no
effect on it.

### backup delete

```bash
quicbaas --transport grpc backup delete <backup-id> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `-y`, `--yes` | bool | `false` | Skip the confirmation prompt |
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Shown in the output |

### backup verify

```bash
quicbaas --transport grpc backup verify <backup-id> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Shown in the output |
| `--encrypt-key` | string | — | Key of an encrypted backup |

### backup status

```bash
quicbaas --transport grpc backup status [backup-id] [flags]
```

With a backup ID, the CLI verifies that backup and prints its details. Without
one, it lists up to ten backups and prints the first one as completed.

| Flag | Type | Default | Description |
|---|---|---|---|
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Shown in the output |

## Server configuration

The node's `backup` section sets how backups are written. Each key can also
be set with `QUICBAAS_BACKUP_<KEY>`, for example `QUICBAAS_BACKUP_ENABLED`.

| Key | Default | Meaning |
|---|---|---|
| `backup.enabled` | `true` | Start the backup manager. With `false`, every backup call fails. |
| `backup.storage_backend` | `local` | Backup store backend (`local`, `s3`, `gcs`, `azure`, `minio`) |
| `backup.default_compression` | `zstd` | `none`, `gzip` or `zstd`; any other value means `zstd` |
| `backup.default_encryption` | `aes-256-gcm` | `none` or `aes-256-gcm`. With no `encryption_key`, the node logs a warning and writes unencrypted backups. |
| `backup.encryption_key` | — | 32-byte key, base64 or raw |
| `backup.work_dir` | `<storage.data_dir>/backups` and `<storage.data_dir>/backup-work` | Backup store path and work directory |
| `backup.timeout` | `30m` | Timeout of one backup operation |

The node has no scheduled-backup configuration. To take backups on a
schedule, run `quicbaas backup create` from cron or another scheduler.

## Errors

| Message | Cause |
|---|---|
| `encryption key is required when using AES-256 encryption` | `--encryption aes256` without `--encrypt-key` |
| `encryption key must be exactly 32 bytes for AES-256, got N bytes` | `--encrypt-key` of the wrong length |
| `invalid point-in-time timestamp` | `--point-in-time` is not RFC 3339 |
| `Unimplemented` on delete, verify or status | The default `unix` transport; use `--transport grpc` |

## See also

- [User guide](user.md)
- [Architecture](architecture.md)
- [API](api.md)
