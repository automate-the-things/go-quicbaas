# Backup & Restore — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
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

## Credentials file

The CLI reads `~/.quicbaas/backup-credentials.yaml` (or `--credentials-file`)
to fill in the storage flags. It checks the file and the flags, but the node
writes to its own configured backup store, so these settings do not move a
backup elsewhere.

```yaml
default_profile: production-s3
profiles:
  production-s3:
    type: s3            # local, s3, azure, gcs
    bucket: quicbaas-backups
    region: us-west-2
    credentials:
      access_key: ${AWS_ACCESS_KEY_ID}
      secret_key: ${AWS_SECRET_ACCESS_KEY}
    config:
      endpoint: https://s3.example.com
```

- Each profile has `type`, `bucket`, `container`, `region`, `credentials` and
  `config`.
- `${VAR}` and `$VAR` in the file are replaced with environment variables.
- `--profile` picks a profile; without it the CLI uses `default_profile`.
- Flags always win. For the S3 and Azure credentials, a value in the file
  wins over the environment variable. For all other settings, the environment
  variable wins over the file.
- Keys the CLI reads from a profile: `credentials.session_token`,
  `config.use_ssl` and `config.use_path_style` (s3),
  `credentials.connection_string` (azure), `credentials.credentials_file` and
  `config.project_id` (gcs), `config.base_path` (local).
- An S3-compatible server is type `s3` with `config.endpoint`. Set
  `use_path_style: true` when the server does not resolve `<bucket>.<endpoint>`,
  and `use_ssl: false` when it has no TLS. No flag or environment variable sets
  these two.

Keep the file private: `chmod 600 ~/.quicbaas/backup-credentials.yaml`.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `backup store unavailable: no qrdb node is running` | The node's qrdb node is not up. Start it and retry; nothing was changed. |
| A backup call fails because the `backup manager` service is not configured | `backup.enabled` is `false` on the node. |
| `encryption key must be exactly 32 bytes for AES-256` | `--encrypt-key` is not 32 bytes long. |
| A restore left keys that were not in the backup | A restore overwrites the keys in the backup and does not delete other keys. |
| `--skip-existing` or `--point-in-time` had no effect | The node does not take these options; it restores every key in the backup. |

## See also

- [CLI reference](cli.md)
- [API](api.md)
- [Architecture](architecture.md)
