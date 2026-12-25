# Security Hardening — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Feature folder: `docs/security-hardening/`.

**No dedicated command group.** Hardening is not a verb; it is the posture a
deployment is configured into. There is no `quicbaas harden`.

What exists at the command line is the small set of flags that select a
security-relevant mode at start, plus the verbs in other feature groups that
report or change posture.

## Flags that select posture

| Flag | Binary | Default | Effect |
|---|---|---|---|
| `--fips` | both (global) | `false` | FIPS 140-3 mode, bound to `security.fips_mode` |
| `--tls` | `quicbaas` | `false` | Enable TLS on the client transport |
| `--tls-ca` | `quicbaas` | auto-detected from `--data-dir` | Trust anchor |
| `--tls-cert` / `--tls-key` | `quicbaas` | none | mTLS client credentials |
| `--http-address` | `quicbaasd start`, `node`, `cluster` | config `server.host`, else `127.0.0.1` | Sets `server.host`, the bind host of the node's listeners. **`0.0.0.0` publishes the API.** |
| `--http-port` | `quicbaasd start`, `node`, `cluster` | `server.rest.port` (`8443`) | REST port; a value above 0 enables REST, `0` turns it off |

```bash
quicbaasd start --fips --http-port 18080 --http-address 127.0.0.1
quicbaas --tls --tls-ca /etc/quicbaas/ca.crt --tls-cert client.crt --tls-key client.key iam user list
```

The default bind is loopback. Changing it is the highest-consequence flag on
either binary; write it explicitly in a unit file rather than inheriting it
from a config file.

## Verbs elsewhere that report or change posture

```bash
quicbaas barrier status                       # sealed or not — ../barrier/
quicbaas iam session list                     # live sessions — ../iam/
quicbaas iam audit query --outcome failure    # denials — ../audit-logging/
quicbaas iam tenant barrier status            # per-tenant isolation — ../multi-tenancy/
quicbaas kms key set-safety <key-name>        # AEAD usage limits of a key
quicbaas kms safety                           # AEAD usage monitoring for keys and DEKs
```

## Where the settings live

Almost all of hardening is configuration, not command line:

- `security.*` — `fips_mode`, `tls_client_auth`, `require_authz`,
  `authz_mode`, `liveness_cache_ttl`, and the `insecure_dev_mode` switch that
  must never be true outside a development machine. These accept environment
  overrides: `QUICBAAS_SECURITY_AUTHZ_MODE`, `QUICBAAS_SECURITY_REQUIRE_AUTHZ`,
  `QUICBAAS_SECURITY_TLS_CLIENT_AUTH`, `QUICBAAS_SECURITY_INSECURE_DEV_MODE`,
  `QUICBAAS_SECURITY_LIVENESS_CACHE_TTL`. `security.require_mtls` refuses a
  client without a certificate from the trusted CA. TLS has no key and no
  override: every network listener is TLS-only.
- `server.host` and `server.{rest,grpc,mcp}.bind_address` — ingress. The
  enabled REST, gRPC and MCP listeners must resolve to the same host; a start
  with two different hosts is refused and names the first disagreeing key.
- `server.sealed_bind_host` (`QUICBAAS_SERVER_SEALED_BIND_HOST`) — the
  pre-unseal surface, bound independently and defaulting to loopback. See
  [`../bootstrap/user.md`](../bootstrap/user.md).
- `raft.mutual_tls` (`QUICBAAS_RAFT_MUTUAL_TLS`, default `true`) and
  `QUICBAAS_RAFT_TLS_CERT_FILE`, `QUICBAAS_RAFT_TLS_KEY_FILE`,
  `QUICBAAS_RAFT_TLS_CA_FILE`.

[`engineering.md`](engineering.md) is the reference for all of them.
