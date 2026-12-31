# Backup & Restore — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/backup-restore/`.

## What a backup contains

A backup holds the embedded qrdb node's platform keyspace: every key and value
the node stores, tenant data included, written as one shard. A restore writes
those keys back and overwrites their current values. Keys created after the
backup stay in place; a restore does not delete them.

## Prerequisites

- A running node with `backup.enabled: true` (`quicbaasd` defaults to `false`). See the
  configuration keys in [cli.md](cli.md#server-configuration).
- To encrypt backups, `backup.encryption_key` set to a 32-byte key. Without it
  the node writes unencrypted backups and logs a warning.
- A token with the permission for each task: `backup:create`, `backup:list`,
  `backup:read` (status), `backup:delete`, and for restore and verify
  `backup:create` over REST or `backup:restore` / `backup:verify` over gRPC and
  MCP. See [api.md](api.md).

## First run

```bash
quicbaas backup create first-backup
quicbaas backup list
```

`create` prints the new backup's ID. `list` shows it with its size and time.

## Common tasks

### Take a backup

```bash
quicbaas backup create nightly
```

The node chooses compression and encryption from its configuration, and every
backup holds the whole keyspace. The name is not stored: keep the backup ID.

### Check a backup

```bash
quicbaas backup verify <backup-id>
```

### Restore a backup

```bash
quicbaas backup restore <backup-id>
```

The node verifies the backup's checksums first, then writes every key in it.

### Delete a backup

```bash
quicbaas backup delete <backup-id> --yes
```

### Back up on a schedule

The node has no backup schedule of its own. Run `quicbaas backup create`
from cron or another scheduler.

## Where backups are stored

The node writes to its own configured backup store, and no command can move a
backup elsewhere. `quicbaas backup` refuses the storage flags,
`--credentials-file` and `--profile` included, and reads no credentials file.
See [cli.md](cli.md#server-configuration) for the node's settings.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `backup store unavailable: no qrdb node is running` | The node's qrdb node is not up. Start it and retry; nothing was changed. |
| A backup call fails because the `backup manager` service is not configured | `backup.enabled` is `false` on the node. |
| A command fails with `--<flag> is not supported` | The node uses its own backup settings, and the command did nothing. Leave the flag out; the refused flags are in [cli.md](cli.md#errors). |
| A restore left keys that were not in the backup | A restore overwrites the keys in the backup and does not delete other keys. |

## See also

- [CLI reference](cli.md)
- [API](api.md)
- [Architecture](architecture.md)
