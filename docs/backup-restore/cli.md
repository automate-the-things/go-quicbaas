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
| `create`, `list`, `restore`, `delete`, `verify`, `status` | yes | yes | yes | yes | yes |

## Flags on every verb

| Flag | Type | Default | Description |
|---|---|---|---|
| `--output` | string | `table` | Output format (`json`, `yaml`, `table`, `raw`) |

The node writes to and reads from its own configured backup store, and no
request can change it. On every transport, every verb refuses the storage flags
`--storage-type`, `--bucket`, `--region`, `--endpoint`, `--container`,
`--credentials-file`, `--profile` and `--storage-path`: the command fails and
sends nothing to the node.

## Verbs

### backup create

```bash
quicbaas backup create <name> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--incremental` | bool | `false` | Ask for an incremental backup |

The node creates the backup with its configured compression and encryption. With
`--compression`, `--encryption` or `--encrypt-key` the command fails and no
backup is made. The output shows the compression and encryption the node reported, or
`not reported by the node`.

Only `grpc` and `mcp` send `--incremental`. Over `grpc` it labels the backup
incremental; over `mcp` the node ignores it (`MISSING`). Over `mcp`, `rest`,
`quic` and `embedded` the node reads the type from the backup name: the name
`incremental` labels the backup incremental, any other name makes it full. Over
`unix` every backup is full. The content is the whole store in each case. The
name itself is not stored.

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
| `--limit` | int | `100` | Maximum number of backups to list; only `grpc`, `mcp` and `embedded` send it, the other transports list up to 100 |

### backup restore

```bash
quicbaas backup restore <backup-id> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `--verify` | bool | `true` | Verify the backup before restoring |

The node always verifies checksums before restoring, overwrites keys that
exist, and restores the whole backup. `--verify=false` has no effect on it.
With `--point-in-time`, `--skip-existing` or `--encrypt-key` the command fails
and nothing is restored.

### backup delete

```bash
quicbaas backup delete <backup-id> [flags]
```

| Flag | Type | Default | Description |
|---|---|---|---|
| `-y`, `--yes` | bool | `false` | Skip the confirmation prompt |

The command fails when the node reports that it did not delete the backup.

### backup verify

```bash
quicbaas backup verify <backup-id> [flags]
```

The node reads the backup with its own `backup.encryption_key`. With
`--encrypt-key` the command fails and nothing is verified.

### backup status

```bash
quicbaas backup status [backup-id] [flags]
```

With a backup ID, the CLI verifies that backup and prints its details. Without
one, it lists the backups and prints the first one as completed. The list is in order
of backup ID, not of time, so the first one need not be the newest.

## Server configuration

The node's `backup` section sets how backups are written. Every key except
`encryption_key` can also be set with `QUICBAAS_BACKUP_<KEY>`, for example
`QUICBAAS_BACKUP_ENABLED`.

| Key | Default | Meaning |
|---|---|---|
| `backup.enabled` | `false` | Set `true` to start the backup manager. With `false`, every backup call fails. |
| `backup.storage_backend` | `local` | Backup store backend (`local`, `s3`, `gcs`, `azure`). The section has no key for a bucket, container, region, endpoint or credential, and the node passes only a path and the prefix `backups` to the store. |
| `backup.default_compression` | `zstd` | `none`, `gzip` or `zstd`; any other value means `zstd` |
| `backup.default_encryption` | `aes-256-gcm` | `none` or `aes-256-gcm`. With no `encryption_key`, the node logs a warning and writes unencrypted backups. |
| `backup.encryption_key` | — | 32-byte key, base64 or raw. With `aes-256-gcm` and a key of another length, the server does not start. |
| `backup.work_dir` | — | Backup store path and work directory. When it is not set, the store path is `<storage.data_dir>/backups` and the work directory `<storage.data_dir>/backup-work`. |
| `backup.timeout` | `30m` | Timeout of a scheduled backup. The node runs none, so the key has no effect. |

The node has no scheduled-backup configuration. To take backups on a
schedule, run `quicbaas backup create` from cron or another scheduler.

## Errors

| Message | Cause |
|---|---|
| `--<flag> is not supported: ...` | A storage flag, or another flag the node does not carry out. The message names the flag; drop it and run the command again. |
| `invalid point-in-time timestamp` | `--point-in-time` is not RFC 3339 |

## See also

- [User guide](user.md)
- [Architecture](architecture.md)
- [API](api.md)
