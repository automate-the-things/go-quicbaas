# Backup & Restore — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/backup-restore/`.

## What a backup contains

A backup holds the embedded qrdb node's platform keyspace: every key and value
the node stores, tenant data included, written as one shard. A restore writes
those keys back and overwrites their current values. Keys created after the
backup stay in place; a restore does not delete them.

## Prerequisites

- A running node with `backup.enabled: true` (the default). See the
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

The node chooses compression and encryption from its configuration. For an
incremental backup, use the gRPC transport:

```bash
quicbaas --transport grpc backup create nightly-incr --incremental
```

### Check a backup

```bash
quicbaas --transport grpc backup verify <backup-id>
```

### Restore a backup

```bash
quicbaas backup restore <backup-id>
```

The node verifies the backup's checksums first, then writes every key in it.

### Delete a backup

```bash
quicbaas --transport grpc backup delete <backup-id> --yes
```

### Back up on a schedule

The node has no backup schedule of its own. Run `quicbaas backup create`
from cron or another scheduler.

## Credentials file

The CLI reads `~/.quicbaas/backup-credentials.yaml` (or `--credentials-file`)
to fill in the storage flags. It checks the file and the flags, but the node
writes to its own configured backup store, so these settings do not move a
backup elsewhere.

```yaml
default_profile: production-s3
profiles:
  production-s3:
    type: s3            # local, s3, azure, gcs, minio
    bucket: quicbaas-backups
    region: us-west-2
    credentials:
      access_key: ${AWS_ACCESS_KEY_ID}
      secret_key: ${AWS_SECRET_ACCESS_KEY}
    config:
      endpoint: https://kms.example.com
```

- Each profile has `type`, `bucket`, `container`, `region`, `credentials` and
  `config`.
- `${VAR}` and `$VAR` in the file are replaced with environment variables.
- `--profile` picks a profile; without it the CLI uses `default_profile`.
- Flags win over environment variables, which win over the file.
- Keys the CLI reads from a profile: `credentials.session_token` (s3),
  `credentials.connection_string` (azure), `credentials.credentials_file` and
  `config.project_id` (gcs), `config.use_ssl` (minio), `config.base_path`
  (local).

Keep the file private: `chmod 600 ~/.quicbaas/backup-credentials.yaml`.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `backup store unavailable: no qrdb node is running` | The node's qrdb node is not up. Start it and retry; nothing was changed. |
| A backup call fails with a "backup manager" not configured error | `backup.enabled` is `false` on the node. |
| `Unimplemented` from `delete`, `verify` or `status` | The default Unix transport carries only create, list and restore. Add `--transport grpc`. |
| `encryption key must be exactly 32 bytes for AES-256` | `--encrypt-key` is not 32 bytes long. |
| A restore left keys that were not in the backup | A restore overwrites the keys in the backup and does not delete other keys. |
| `--skip-existing` or `--point-in-time` had no effect | The node does not take these options; it restores every key in the backup. |

## See also

- [CLI reference](cli.md)
- [API](api.md)
- [Architecture](architecture.md)
