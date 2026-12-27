# Backup & Restore — User Guide

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/backup-restore/`.

QuicBaaS supports a credentials file for managing multiple storage backend profiles.

## What a Backup Contains

A server backup holds the embedded qrdb node's platform keyspace: every
key and value the node stores, tenant data included, written as one
shard. A restore writes those keys back, overwriting their current
values. Keys created after the backup are left in place. When no qrdb node
is running, creating or restoring a backup fails with "backup store
unavailable" and changes nothing.

## Credentials File Location

Default location: `~/.quicbaas/backup-credentials.yaml`

Override with: `--credentials-file /path/to/credentials.yaml`

## File Format

```yaml
# Default profile when --profile is not specified
default_profile: production-s3

profiles:
  # Profile name
  production-s3:
    type: s3
    bucket: quicbaas-backups
    region: us-west-2
    credentials:
      access_key: ${AWS_ACCESS_KEY_ID}
      secret_key: ${AWS_SECRET_ACCESS_KEY}
    config:
      endpoint: https://s3.example.com  # Optional
```

## Profile Configuration

### Common Fields

| Field | Required | Description |
|-------|----------|-------------|
| `type` | Yes | Storage type (local, s3, azure, gcs) |
| `bucket` | Varies | Bucket name (s3, gcs) |
| `container` | Varies | Container name (azure) |
| `region` | No | Region (s3) |
| `credentials` | No | Credential key-value pairs |
| `config` | No | Additional configuration |

### S3 Profile

```yaml
production-s3:
  type: s3
  bucket: quicbaas-backups
  region: us-west-2
  credentials:
    access_key: ${AWS_ACCESS_KEY_ID}
    secret_key: ${AWS_SECRET_ACCESS_KEY}
  config:
    endpoint: https://s3.custom.com  # Optional
```

A `session_token` (or `aws_session_token`) next to static keys is refused
for `s3`: the storage library cannot send a session token with
static keys, so the request would go out without it. Use
temporary credentials by omitting `access_key` and `secret_key`; the backend
then uses the environment credential chain, which reads `AWS_ACCESS_KEY_ID`,
`AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN`.

An `endpoint` without a scheme gets `http://` only when `use_ssl` is `false`;
otherwise it is dialled over HTTPS. A `use_ssl`
that is not `true` or `false` is refused. An endpoint whose scheme
contradicts an explicit `use_ssl` (`http://` with `use_ssl: true`, or
`https://` with `use_ssl: false`) is refused.

### Azure Profile

```yaml
staging-azure:
  type: azure
  container: quicbaas-backups
  credentials:
    account_name: ${AZURE_STORAGE_ACCOUNT}
    account_key: ${AZURE_STORAGE_KEY}
    # Azure takes account_name and account_key only; connection strings
    # and SAS tokens are refused.
```

### GCS Profile

```yaml
production-gcs:
  type: gcs
  bucket: quicbaas-backups
  credentials:
    credentials_file: ${GOOGLE_APPLICATION_CREDENTIALS}
  config:
    project_id: my-gcp-project
```

### S3-Compatible Server Profile

An S3-compatible server is reached by the `s3` type with an `endpoint`; it has
no type of its own.

```yaml
local-s3:
  type: s3
  bucket: quicbaas-backups
  region: us-east-1
  credentials:
    access_key: ${S3_ACCESS_KEY}
    secret_key: ${S3_SECRET_KEY}
  config:
    endpoint: localhost:9000
    use_path_style: true
    use_ssl: false
```

Set `use_path_style: true` when the server does not resolve
`<bucket>.<endpoint>` host names; without it the bucket is part of the host
name. `use_ssl: false` turns TLS off; leave it out for a server with TLS. A
region is always sent: `us-east-1` unless you set one.

### Local Profile

```yaml
local-dev:
  type: local
  config:
    base_path: /var/lib/quicbaas/backups
```

## Environment Variable Expansion

Credentials support environment variable references using `${VAR}` or `$VAR` syntax.

```yaml
credentials:
  access_key: ${AWS_ACCESS_KEY_ID}      # Recommended
  secret_key: $AWS_SECRET_ACCESS_KEY    # Also works
```

Variables are expanded at runtime, allowing secure credential management through environment variables.

## Profile Selection

### Via CLI Flag

```bash
quicbaas backup create my-backup --profile production-s3
```

### Via Default Profile

Set `default_profile` in the credentials file:

```yaml
default_profile: production-s3
```

Then use without `--profile`:
```bash
quicbaas backup create my-backup --credentials-file ~/.quicbaas/backup-credentials.yaml
```

## Credential Resolution Priority

When multiple credential sources exist, QuicBaaS resolves them in order:

1. **CLI flags** (highest priority)
2. **Environment variables**
3. **Credentials file profile**
4. **Cloud provider defaults** (AWS chain, Azure DefaultCredential, GCP ADC)

Example: If `--bucket` is specified on CLI, it overrides the profile's bucket setting.

## Security Best Practices

### File Permissions

Restrict access to the credentials file:

```bash
chmod 600 ~/.quicbaas/backup-credentials.yaml
```

### Never Store Raw Credentials

Use environment variable references instead of hardcoded values:

```yaml
# Good - uses environment variable
credentials:
  access_key: ${AWS_ACCESS_KEY_ID}

# Bad - hardcoded credential
credentials:
  access_key: AKIAIOSFODNN7EXAMPLE
```

### Use Secrets Management

Populate environment variables from a secrets manager:

```bash
export AWS_ACCESS_KEY_ID=$(vault kv get -field=access_key secret/quicbaas)
export AWS_SECRET_ACCESS_KEY=$(vault kv get -field=secret_key secret/quicbaas)

quicbaas backup create my-backup --profile production-s3
```

### Separate Profiles for Environments

Use distinct profiles for different environments:

```yaml
profiles:
  production-s3:
    type: s3
    bucket: quicbaas-prod-backups
    # ...

  staging-s3:
    type: s3
    bucket: quicbaas-staging-backups
    # ...
```

### Use Temporary Credentials

For AWS (`s3`), prefer temporary credentials. A session token cannot be set next
to static keys in the profile (that config is refused, because the storage
library would drop the token). Leave `access_key`, `secret_key` and
`session_token` out of the profile and export the temporary credentials
instead; the environment credential chain picks them up:

```bash
export AWS_ACCESS_KEY_ID=...
export AWS_SECRET_ACCESS_KEY=...
export AWS_SESSION_TOKEN=...
```

## Complete Example

```yaml
# ~/.quicbaas/backup-credentials.yaml
default_profile: production-s3

profiles:
  production-s3:
    type: s3
    bucket: quicbaas-prod-backups
    region: us-west-2
    credentials:
      access_key: ${AWS_ACCESS_KEY_ID}
      secret_key: ${AWS_SECRET_ACCESS_KEY}

  staging-azure:
    type: azure
    container: quicbaas-staging
    credentials:
      account_name: ${AZURE_STORAGE_ACCOUNT}
      account_key: ${AZURE_STORAGE_KEY}

  production-gcs:
    type: gcs
    bucket: quicbaas-gcs-backups
    credentials:
      credentials_file: ${GOOGLE_APPLICATION_CREDENTIALS}
    config:
      project_id: my-gcp-project

  local-s3:
    type: s3
    bucket: quicbaas-local
    region: us-east-1
    credentials:
      access_key: ${S3_ACCESS_KEY}
      secret_key: ${S3_SECRET_KEY}
    config:
      endpoint: localhost:9000
      use_path_style: true
      use_ssl: false

  local-dev:
    type: local
    config:
      base_path: /var/lib/quicbaas/backups
```

## See Also

- [Backup CLI Commands](cli.md)
- Backup Storage Backends
- Backup and Recovery Operations
