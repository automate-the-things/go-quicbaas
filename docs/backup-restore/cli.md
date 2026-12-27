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
quicbaas backup delete <backup-id> --yes
quicbaas backup verify <backup-id>
quicbaas backup status <backup-id>
```

## Transport

The global `--transport` flag (default `unix`; also `grpc`, `rest`, `quic`,
`mcp`, `embedded`) picks how the verbs reach the node.

| Verb | `grpc` | `rest`, `quic` | `unix` (default) | `mcp` | `embedded` |
|---|---|---|---|---|---|
| `create`, `list`, `restore`, `delete`, `verify`, `status` | placeholder | yes | yes | yes | yes |

On `grpc` every verb returns a placeholder answer and sends nothing to the node.
No backup is made.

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

On `create`, `list` and `restore`, the CLI checks the storage flags and takes
credentials from flags, environment variables, the credentials file and the cloud
provider's default chain. Flags always win. For the S3, Azure and MinIO
credentials, a value in the file wins over the environment variable. For all
other settings, the environment variable wins over the file. `delete`, `verify`
and `status` accept the flags and ignore them. The environment variables the CLI
reads are:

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
configured compression and encryption, not the flags. Only `mcp` sends
`--incremental`, and the node ignores it (`MISSING`). Over `mcp`, `rest`, `quic`
and `embedded` the node reads the type from the backup name: the name
`incremental` labels the backup incremental, any other name makes it full. Over
`unix` every backup is full. The content is the whole store in each case. The
name itself is not stored. Over `grpc` no backup is created.

```bash
quicbaas backup create nightly
quicbaas backup create nightly --output json
```

### backup list

```bash
quicbaas backup list [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--limit` | int | `100` | Maximum number of backups to list; only `mcp` and `embedded` send it, the other transports list up to 100 |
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
quicbaas backup delete <backup-id> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `-y`, `--yes` | bool | `false` | Skip the confirmation prompt |
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Shown in the output |

### backup verify

```bash
quicbaas backup verify <backup-id> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--storage-path` | string | — | Accepted; not shown in the output |
| `--encrypt-key` | string | — | Key of an encrypted backup |

### backup status

```bash
quicbaas backup status [backup-id] [flags]
```

With a backup ID, the CLI verifies that backup and prints its details. Without
one, it lists the backups and prints the first one as completed. The list is in order
of backup ID, not of time, so the first one need not be the newest.

| Flag | Type | Default | Description |
|---|---|---|---|
| `--storage-path` | string | `/var/lib/quicbaas/backups` | Accepted; not shown in the output |

## Server configuration

The node's `backup` section sets how backups are written. A key can also be set
with `QUICBAAS_BACKUP_<KEY>`, for example `QUICBAAS_BACKUP_ENABLED`. For
`timeout` and the settings of `storage_config`, the variable is read only when
the configuration file names the key, even with an empty value.

| Key | Default | Meaning |
|---|---|---|
| `backup.enabled` | `false` | Set `true` to start the backup manager. With `false`, every backup call fails. |
| `backup.storage_backend` | `local` | Where backups go: a store type (`local`, `s3`, `minio`, `gcs`, `azure`) or the name of an entry of `object_storage.backends`. `local` is always the type. A named entry is used with its own `type` and `config`. |
| `backup.storage_config` | — | Settings of the store when `storage_backend` is a type; all of them are passed to the store. The node does not start when a required setting is missing, or when this key is set next to a named entry. See [Backup destination](#backup-destination). |
| `backup.default_compression` | `zstd` | `none`, `gzip` or `zstd`; any other value means `zstd` |
| `backup.default_encryption` | `aes-256-gcm` | `none` or `aes-256-gcm`; an empty value means `none`. Any other value stops the start, and the error lists the valid ones. With `aes-256-gcm` and no `encryption_key`, the node logs a warning and writes unencrypted backups. |
| `backup.encryption_key` | — | 32-byte key, base64 or raw. With `aes-256-gcm` and a key of another length, the server does not start. |
| `backup.work_dir` | — | Work directory, and the store path of the type `local`. `storage_config.path` overrides the store path; the work directory stays `work_dir`. When `work_dir` is not set, the store path is `<storage.data_dir>/backups` and the work directory `<storage.data_dir>/backup-work`. |
| `backup.timeout` | `30m` | Timeout of a scheduled backup. The node runs none, so the key has no effect. |

These rules apply when `backup.enabled` is `true`. With `false`, the node does
not read the other keys.

### Backup destination

| Type | Required in `storage_config` |
|---|---|
| `local` | Nothing; `path` is optional |
| `s3` | `bucket` and `region`; `access_key` and `secret_key` together, or neither to use the AWS credential chain |
| `minio` | `endpoint`, `bucket`, `access_key` and `secret_key` |
| `gcs` | `bucket`; the credentials are the Application Default Credentials, for example the key file that `GOOGLE_APPLICATION_CREDENTIALS` names |
| `azure` | `container`, `account_name` and `account_key` |

`prefix` is optional for every type and defaults to `backups`. A named entry
of `object_storage.backends` needs the same settings in its `config`, and also
`path` when its type is `local`. The error for a missing setting names its
key, for example `backup.storage_config.bucket`.

```yaml
backup:
  enabled: true
  storage_backend: s3
  storage_config:
    bucket: my-quicbaas-backups
    region: us-east-1
    access_key: ""  # QUICBAAS_BACKUP_STORAGE_CONFIG_ACCESS_KEY
    secret_key: ""  # QUICBAAS_BACKUP_STORAGE_CONFIG_SECRET_KEY
```

The node reads the two keys from the environment variables named in the
comments. The file must name each key for its variable to be read.

### Schedule

The node has no scheduled-backup configuration. To take backups on a
schedule, run `quicbaas backup create` from cron or another scheduler.

## Errors

| Message | Cause |
|---|---|
| `encryption key is required when using AES-256 encryption` | `--encryption aes256` without `--encrypt-key` |
| `encryption key must be exactly 32 bytes for AES-256, got N bytes` | `--encrypt-key` of the wrong length |
| `invalid point-in-time timestamp` | `--point-in-time` is not RFC 3339 |

## See also

- [User guide](user.md)
- [Architecture](architecture.md)
- [API](api.md)
