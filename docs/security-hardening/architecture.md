# Security Hardening — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/security-hardening/`.

Hardening is a set of defaults and gates spread across the transports, the
configuration validator and the server start. This page says where each one
sits. Key management, the barrier, secrets and audit have their own folders:
[`../kms/`](../kms/), [`../barrier/`](../barrier/), [`../secrets/`](../secrets/)
and [`../audit-logging/`](../audit-logging/). Authorization decisions are made
by go-qrdb ([docs](https://github.com/automate-the-things/go-qrdb/tree/main/docs));
keys and certificates are held by go-xkms
([docs](https://github.com/automate-the-things/go-xkms/tree/main/docs)).

## Layers

```
client
  │ TLS (the node's listeners are TLS-only)
  ▼
listener on server.host (or the per-protocol bind_address), loopback by default
  │
  ▼
transport protections (REST middleware / gRPC interceptors)   — api.md
  │
  ▼
sealed-window gate: while the barrier is sealed, only the allowlist answers
  │
  ▼
authorization gate: default-deny, decided by go-qrdb
  │
  ▼
handlers and services
```

## Configuration gates at start

`pkg/config/validator.go` refuses to start a node whose configuration would
weaken this posture:

| Gate | Refuses when | Key reported |
|---|---|---|
| Fail-open authorization | `security.require_authz` is false, REST, gRPC or MCP is enabled, and `security.insecure_dev_mode` is not true | `security.require_authz` |
| TLS for network serving | REST, gRPC or MCP is enabled without TLS | `security.tls_enabled` |
| One listen host | Two enabled listeners among REST, gRPC and MCP resolve to different hosts (`ServerConfig.NodeListenHost`) | the first disagreeing `server.*.bind_address` |
| Rate limit | `server.rest.rate_limit` is below `-1` | `server.rest.rate_limit` |

TLS has no configuration key (`SecurityConfig.TLSEnabled` is not read from
the file or the environment), so the TLS gate only fires for an in-process
caller that clears the field. The Unix socket is not a network transport and
does not trigger the authorization gate.

## Transport security

- The REST, gRPC and MCP listeners run on the embedded go-qrdb node's unified
  server, whose transports are TLS-only.
- The REST server's own TLS configuration (`pkg/api/rest/server.go`), the gRPC
  server and client (`pkg/api/grpc/tls.go`, `client_options.go`) and the REST
  client (`pkg/api/rest/client.go`) set TLS 1.3 as the minimum version. So
  does the fleet spawn server (`pkg/fleet/spawn_server_auth.go`).
- The fleet enrollment client (`pkg/fleet/enrollment.go`) and the deploy
  preflight check (`pkg/fleet/deploy/preflight.go`) accept TLS 1.2.
- Client certificates: `security.tls_client_auth` turns on client
  authentication; by default a certificate is verified if given.
  `security.require_mtls` requires one that chains to the trusted CA.
- Raft traffic between nodes uses mutual TLS by default (`raft.mutual_tls`),
  with `raft.tls_cert_file`, `raft.tls_key_file` and `raft.tls_ca_file`.

## Ingress

- `server.host` defaults to `127.0.0.1`. `quicbaasd --http-address` sets it.
- `server.rest.bind_address`, `server.grpc.bind_address` and
  `server.mcp.bind_address` may override it, but the enabled listeners must
  agree on one host.
- `server.sealed_bind_host` binds the pre-unseal surface independently and
  defaults to loopback, so a node that serves its API on every interface does
  not also publish the unseal surface.
- `server.trusted_proxies` lists the proxies whose `X-Forwarded-For` and
  `X-Real-IP` headers are believed. Every other request is attributed to its
  transport peer.

## Authorization

- `security.require_authz` (default `true`) puts a default-deny scope and RBAC
  gate on the network transports: a request that is not public and not
  cluster mTLS must carry a valid platform token with the required scope.
- `security.authz_mode` sets whether a token's liveness is checked online in
  addition to its signed scopes: `offline`, `online`, or `hybrid` (the
  default), which caches a positive answer for `security.liveness_cache_ttl`
  (15 s by default). A tenant setting can override the mode.
- On MCP, a tool with no permission mapping is denied and is not listed in
  `tools/list`.

## FIPS 140-3 mode

`security.fips_mode` (or `--fips`) asks for FIPS mode. At start the server
checks `crypto/fips140.Enabled()` (`pkg/fips`):

- In a build made with `GOFIPS140` (`make build-fips`, which writes
  `quicbaasd-fips` and the matching CLI), the check passes and the server logs
  the crypto provider and the kernel FIPS status.
- In any other build the server logs a warning and **starts anyway**.

With FIPS mode on, these parts refuse what FIPS does not approve:

- DEK algorithms, at config validation (`pkg/config/kms_fips.go`) and in the
  KMS service (`pkg/service/kms_dek_fips.go`);
- the WebSocket transport, which is unavailable in FIPS-only mode
  (`pkg/api/websocket`);
- the signal bridge (`pkg/signalbridge/fips.go`);
- the SSH algorithms of a remote deploy (`pkg/fleet/deploy/fips.go`);
- HMAC secrets for JWTs below the FIPS minimum (`pkg/xkms/jwt_fips.go`).

## Remote deploy host keys

`pkg/fleet/deploy` verifies SSH host keys fail-closed: a dial with no host-key
policy is refused unless the spec sets `InsecureHostKey`, which accepts any
host key.

## Agent image trust

`pkg/orchestration` resolves a trust level for each agent execution: `none`,
`pinned` (an immutable image digest, checked after launch, with optional
detached signature material), `attested` (plus a host TPM quote) or
`measured` (plus the image and configuration digest extended into a PCR). A
required level that the host cannot meet is refused.
