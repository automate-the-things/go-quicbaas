# Security Hardening — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/security-hardening/`.

Hardening is the posture a deployment is configured into. There is no
hardening command: you set configuration before the server starts, then check
the result with commands from other features.

## Prerequisites

- A `quicbaasd` binary and a configuration file you control.
- A TLS certificate, key and CA for the node, or the ones the server
  generates under its data directory on first start.
- For a cluster: a certificate, key and CA for Raft traffic between nodes, or
  the ones the nodes provision themselves.
- For `security.fips_mode`: a host whose kernel runs in FIPS mode. On any
  other host the start is refused.

## First run: a hardened node

```yaml
server:
  host: 127.0.0.1            # loopback; set a private interface, never 0.0.0.0 by habit
  sealed_bind_host: 127.0.0.1
  trusted_proxies: []        # list your load balancer here, and nothing else
  rest:
    enabled: true
    port: 8443
    rate_limit: 1000         # per source address; -1 turns it off

security:
  fips_mode: true
  require_authz: true        # the default; leave it on
  insecure_dev_mode: false   # the default; never true outside a development machine
  require_mtls: true         # refuse clients without a certificate from a trusted CA
  authz_mode: hybrid         # offline, online or hybrid (the default)

raft:                        # a cluster's own mutual TLS material
  tls_cert_file: /etc/quicbaas/raft.crt
  tls_key_file: /etc/quicbaas/raft.key
  tls_ca_file: /etc/quicbaas/ca.crt
```

```bash
quicbaasd start --config /etc/quicbaas/config.yaml
quicbaas barrier status
```

TLS cannot be turned off by configuration: every network listener is
TLS-only.

## Common tasks

### Initialize and unseal the barrier

Choose a 3-of-5 Shamir split with `quicbaasd init`, before the first start. The
`barrier init-shamir` verb was removed (#1830); see
[the Shamir flow](../bootstrap/cli.md#shamir-the-ceremony-flow).

```bash
quicbaasd init --barrier-strategy shamir --shares 5 --threshold 3 \
  --so-pin "<SO PIN>" --user-pin "<user PIN>"
```

Then start the node. Each officer claims a share, and a quorum of them unseals
the barrier: each officer submits their own share over the API, see
[Unseal after a restart](../barrier/user.md#unseal-after-a-restart). To read the
result:

```bash
quicbaas barrier status
```

While the barrier is sealed only the pre-unseal surface answers, on
`server.sealed_bind_host`. See [`../barrier/`](../barrier/) and
[`../bootstrap/user.md`](../bootstrap/user.md).

### Review live sessions and denials

```bash
quicbaas iam session list
quicbaas iam session revoke <id>
quicbaas iam audit query --outcome failure
```

### Check the response headers

The browser security headers are sent by the sealed-window listener only. On a
sealed node:

```bash
curl -ksI https://127.0.0.1:8443/health
```

The response carries `Strict-Transport-Security`, `X-Frame-Options: DENY`,
`X-Content-Type-Options: nosniff` and the other headers listed in
[`api.md`](api.md#security-headers). An unsealed node does not send them; add
them on the load balancer.

### Put the node behind a load balancer

List the balancer's address in `server.trusted_proxies`. Then the rate limit
and the OAuth2 audit records use the client address the balancer forwards.
Without it every request appears to come from the balancer, and all clients
share one rate-limit budget.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| Start refused: `authorization is disabled (require_authz=false) while network transport(s) [...] are enabled` | `security.require_authz: false` with REST, gRPC or MCP on | Set `require_authz: true`. Only a development machine sets `insecure_dev_mode: true` instead. |
| Start refused naming `server.rest.bind_address`, `server.grpc.bind_address` or `server.mcp.bind_address` | Two enabled listeners resolve to different hosts | Give the enabled listeners the same host |
| Start refused: `REST rate limit must be -1 (disabled), 0 (default) or positive` | `server.rest.rate_limit` below `-1` | Use `-1`, `0` or a positive number |
| `429 Too Many Requests`, code `rate_limited` | The source passed its per-second budget | Wait for `Retry-After` (1 second), or raise `server.rest.rate_limit` |
| Start refused: `FIPS mode is not available on this system` | `security.fips_mode` or `--fips` on a host whose kernel is not in FIPS mode | Turn on the kernel's FIPS mode, or leave the setting off |
| Start refused: `TLS CA file is required when client auth is enabled` | `security.tls_client_auth: true` without `security.tls_ca_file` | Set `security.tls_ca_file` |
| `429` on `/oauth2/token` while other routes answer | The OAuth2 limiter, 10 requests per second per peer, which no setting changes | Slow the client down |
| All clients throttled together | Behind a load balancer not listed in `server.trusted_proxies` | List it |
| No `Strict-Transport-Security` header | The node is unsealed: only the sealed-window listener sends it | Add the header on the load balancer |

## See also

- [`cli.md`](cli.md) — the flags and keys that select posture
- [`api.md`](api.md) — the protections on each transport
- [`architecture.md`](architecture.md) — how the protections are built
- [`../kms/user.md`](../kms/user.md) — key management
- [`../secrets/user.md`](../secrets/user.md) — secret storage
