# Secrets — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Configuration, config-value resolution, invariants and errors of the secrets
> engine.

## Configuration

### The seal is required

The secrets manager refuses to store, read or list a secret unless the node has
a barrier and `seal.strategy` is neither empty nor `none`. Set
`seal.enabled: true` and a real strategy, for example the ones in the go-qrdb
seal documentation; there is no switch to turn the check off. The server logs a
warning at start when secrets will be refused. The error and the calls that
still work are in [api.md](api.md#errors).

### The `secrets` block

The block is `SecretsConfig` in `pkg/config/secrets.go`. The server does not apply
`DefaultSecretsConfig`; the defaults that it loads are in
`pkg/config/defaults.go`. An example with every key set:

```yaml
secrets:
  enabled: true
  raft:
    shard_id: 1001
    replica_count: 3
  encryption:
    default_key_id: quicbaas-secrets-key
  versioning:
    enabled: true
    max_versions: 10
  soft_delete:
    enabled: true
    retention_days: 30
```

| Key | Default | Effect |
|---|---|---|
| `secrets.versioning.max_versions` | `0` | The manager prunes each secret to this many versions; 0 or a negative value keeps every version. It applies whatever `versioning.enabled` says, because every write is versioned. |
| `secrets.enabled` | `true` | None: the engine runs whenever it is compiled into the binary. |
| `secrets.raft.shard_id`, `secrets.raft.replica_count` | `0`, `0` | None: secrets live on the embedded go-qrdb node. |
| `secrets.encryption.default_key_id` | (empty) | None. |
| `secrets.versioning.enabled` | `true` | None. |
| `secrets.soft_delete.enabled`, `secrets.soft_delete.retention_days` | `true`, `0` | None: a soft-deleted secret is kept until it is destroyed. |

Of this block the server reads only `versioning.max_versions`
(`secretsMaxVersions` in `pkg/server/lifecycle.go`).

No environment variable is specific to secrets. A key the config file names
can be overridden with `QUICBAAS_` and the key in capitals, with `.` written
`_` (for example `QUICBAAS_SECRETS_VERSIONING_MAX_VERSIONS`).

The encryption algorithms, data-encryption key identifiers and key IDs are in
[api.md](api.md#encryption-options). Key backends are configured in go-xkms:
[go-xkms backends](https://github.com/automate-the-things/go-xkms/blob/main/docs/backends/README.md).

## Secret references in configuration

The resolver registry, the struct processor and the resolution strategies are
go-qrdb's (`pkg/config/secrets` re-exports them); see
[go-qrdb secret resolution](https://github.com/automate-the-things/go-qrdb/blob/main/docs/credentials/secret-resolution.md).
A value is a reference only when it carries a registered scheme; anything else
is used as written.

The server's registry (`pkg/server/secret_registry.go`, `GetSecretRegistry`)
registers these schemes:

| Scheme | Resolver | Resolves from |
|---|---|---|
| `credential://` | go-qrdb `NewCredentialResolver` | go-qrdb's credential store: the caller's tenant's, or the system store for a system caller. Registered when the node has a credential service |
| `kms://path/to/secret` | `LocalKMSResolver` | this server's secrets store |
| `remote-kms://host:port/path` | `RemoteKMSResolver` | another QuicBaaS server; timeout `DefaultRemoteKMSTimeout` (30s), set with `WithTimeout` |

The server registers `RemoteKMSResolver` without a client
(`pkg/server/secret_registry.go`), so every `remote-kms://` value in the
server's config fails with "remote secrets client is nil".

### Generate on first use

`kms://path?ensure=true&len=32&enc=base64` creates the secret through Ensure
when it is absent, and returns the same bytes on every later read. Only the
path names the secret; the query does not.

| Parameter | Default | Values |
|---|---|---|
| `ensure` | `false` | boolean |
| `len` | `32` | positive integer: bytes, or digits for `numeric` |
| `enc` | `base64` | `base64`, `hex`, `numeric`, `raw` |

```yaml
kms:
  backends:
    tpm2:
      srk-auth: kms://config/tpm/srk-auth?ensure=true&len=24&enc=base64
```

A `SecretsClient` that does not implement `SecretsEnsurer` makes an
`ensure=true` reference fail with `ResolutionFailedError`, rather than
reading a secret that does not exist yet.

### Resolution errors

`pkg/config/secrets/errors.go` defines `SecretNotFoundError`,
`ResolutionFailedError`, `RemoteConnectionFailedError`,
`InvalidSecretURIError`, `EntropyGenerationFailedError` and
`UnsupportedSchemeError`, with the tests `IsSecretNotFound`,
`IsResolutionFailed`, `IsRemoteConnectionFailed`, `IsInvalidSecretURI`,
`IsEntropyGenerationFailed` and `IsUnsupportedScheme`.

## Ensure invariants

- `length` must be positive and `encoding` is required (`base64`, `hex`,
  `numeric`, `raw`); otherwise `ErrInvalidSpec`.
- A generated secret records `auto_generated`, `spec_length` and
  `spec_encoding` in its metadata and keeps the value under the data key
  `value`.
- A request whose spec differs from the stored one fails with
  `ErrSecretSpecMismatch`, and the stored value is not returned. A path that
  holds a secret Ensure did not generate is refused too.
- Of concurrent callers, exactly one gets `generated: true`; all get the same
  bytes.
- `MaxSpecLength` (4096) bounds the length used when a generated secret is
  rotated.
- A storage backend without Ensure support fails with
  `ErrEnsureSecretUnsupported`.

## Delivering secrets to containers

`quicbaas secrets fetch` writes the secrets under a prefix to files, for an
init container or sidecar (flags in [cli.md](cli.md#quicbaas-secrets)):

```yaml
initContainers:
  - name: fetch-secrets
    command: ["quicbaas", "secrets", "fetch", "apps/myapp/", "--output-dir", "/secrets"]
    volumeMounts:
      - {name: secrets, mountPath: /secrets}
volumes:
  - name: secrets
    emptyDir: {medium: Memory}
```

The container also needs the server's address (`--transport` and `--address`)
and a stored `quicbaas auth login` session; the command reads no token from the
environment.

## Tests

- `pkg/secrets/ensure_test.go`: Ensure, including the concurrent-caller rule.
- `pkg/config/secrets/*_test.go`: the resolvers and their errors.
- `pkg/api/mcp/authz_secrets_parity_test.go`: MCP tool permissions.

## See also

- [architecture.md](architecture.md)
- [api.md](api.md)
- [dynamic-secrets.md](dynamic-secrets.md)
