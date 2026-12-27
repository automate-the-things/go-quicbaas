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
sealed: transport protections → sealed-window gate (only the allowlist answers)
unsealed: authentication and default-deny authorization by go-qrdb
          → rate limit and body limit on the quicbaas REST routes
  │
  ▼
handlers and services
```

While the barrier is sealed the listener is quicbaas's own, on
`server.sealed_bind_host`. After unseal it is the embedded go-qrdb node's.
[`api.md`](api.md) lists which protection runs on which of the two.

## Configuration gates at start

`pkg/config/validator.go` refuses to start a node whose configuration would
weaken this posture:

| Gate | Refuses when | Key reported |
|---|---|---|
| Fail-open authorization | `security.require_authz` is false, REST, gRPC or MCP is enabled, and `security.insecure_dev_mode` is not true | `security.require_authz` |
| TLS for network serving | REST, gRPC or MCP is enabled without TLS | `security.tls_enabled` |
| One listen host | Two enabled listeners among REST, gRPC and MCP resolve to different hosts (`ServerConfig.NodeListenHost`) | the first disagreeing `server.*.bind_address` |
| Rate limit | `server.rest.rate_limit` is below `-1` | `server.rest.rate_limit` |
| Client CA | `security.tls_client_auth` is true and `security.tls_ca_file` is empty | `security.tls_ca_file` |
| FIPS host | `security.fips_mode` is true and the kernel does not run in FIPS mode (`/proc/sys/crypto/fips_enabled` is not `1`) | `security.fips_mode` |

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
  do the fleet spawn server (`pkg/fleet/spawn_server_auth.go`), the fleet
  enrollment client (`pkg/fleet/enrollment.go`) and the deploy preflight check
  (`pkg/fleet/deploy/preflight.go`).
- Client certificates: by default a certificate is verified if given.
  `security.tls_client_auth` and `security.require_mtls` each require one that
  chains to a trusted CA: the platform CA, or `security.tls_ca_file`.
- Raft traffic between the nodes of a cluster always uses mutual TLS. The
  material comes from `raft.tls_cert_file`, `raft.tls_key_file` and
  `raft.tls_ca_file` when all three are set; otherwise the nodes provision it
  themselves (`raft.raft_enrollment`). The key `raft.mutual_tls` is accepted
  and changes nothing.

## Ingress

- `server.host` defaults to `127.0.0.1`. The `quicbaasd`
  flags `--host` and `--http-address` set it.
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
  gate on the network transports: a request that is not public must be
  authenticated, by a client certificate or a platform token, and hold the
  permission of the operation.
- `security.authz_mode` sets whether a token's liveness is checked online in
  addition to its signed scopes: `offline`, `online`, or `hybrid` (the
  default), which caches a positive answer for `security.liveness_cache_ttl`
  (15 s by default). A tenant setting can override the mode.
- On MCP, a call of a tool with no permission mapping is denied.

## FIPS 140-3 mode

`security.fips_mode` (or `--fips`) asks for FIPS mode. Validation refuses it
on a host whose kernel does not run in FIPS mode. On a host that does, the
server checks `crypto/fips140.Enabled()` (`pkg/fips`) at start:

- In a build made with `GOFIPS140` (`make build-fips`, which writes
  `quicbaasd-fips` and the matching CLI), the check passes and the server logs
  the crypto provider and the kernel FIPS status.
- In any other build the server logs a warning and **starts anyway**.

What the code refuses depends on the Go runtime's FIPS mode, not on
`security.fips_mode`. When `crypto/fips140` is enabled (the default of a FIPS
build):

- DEK algorithms, at config validation (`pkg/config/kms_fips.go`) and in the
  KMS service (`pkg/service/kms_dek_fips.go`), must be FIPS-approved;
- a remote deploy offers only FIPS-approved SSH key exchanges, ciphers and
  MACs (`pkg/fleet/deploy/fips.go`);
- a JWT HMAC secret shorter than 14 bytes is refused
  (`pkg/xkms/jwt_fips.go`).

Under `GODEBUG=fips140=only` the WebSocket transport (`pkg/api/websocket`) and
the signal bridge (`pkg/signalbridge/fips.go`) are unavailable too.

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
