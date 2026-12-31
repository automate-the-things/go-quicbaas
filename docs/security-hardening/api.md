# Security Hardening — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/security-hardening/`.

Hardening has no endpoint of its own. It is a set of protections the
transports apply to a request. The REST protections are middleware in
`pkg/api/rest`; the gRPC ones are interceptors in `pkg/api/grpc`.

A node serves its API in two phases, and they do not run the same chain:

- **Sealed window**: while the barrier is sealed, quicbaas's own REST and gRPC
  listeners serve the unseal and ceremony surface on
  `server.sealed_bind_host`. They run the middleware and interceptors of this
  page.
- **Unsealed node**: after unseal, the embedded go-qrdb node serves REST,
  gRPC, QUIC and MCP. It runs its own chain (authentication, authorization,
  panic recovery on gRPC, QUIC and the Unix socket) and calls the quicbaas
  REST routes through `Server.BindRoute`, which adds client address
  resolution, the rate limit and the request body limit.

## Capabilities

No permission is needed. "Sealed window" marks a protection that runs on the
sealed-window listener only.

| Capability | REST | gRPC | QUIC | MCP | Unix socket | Embedded SDK | Permission |
|---|---|---|---|---|---|---|---|
| Browser security headers | `SecurityHeadersMiddleware`, sealed window | MISSING | MISSING | MISSING | MISSING | MISSING | none |
| Per-source rate limit | `RateLimitMiddleware`, `server.rest.rate_limit`, on the quicbaas routes | MISSING | MISSING | MISSING | MISSING | MISSING | none |
| OAuth2 client-auth rate limit | `RateLimitOAuth2ClientAuth` on `/oauth2/token`, `/oauth2/revoke`, `/oauth2/introspect` | MISSING | MISSING | MISSING | MISSING | MISSING | none |
| Self-registration rate limit | `RateLimitSelfRegistrationBegin` on `/api/v1/auth/register/begin` | MISSING | MISSING | MISSING | MISSING | MISSING | none |
| Client address resolution | `ClientIPMiddleware`, `server.trusted_proxies`, on the quicbaas routes | MISSING | MISSING | MISSING | MISSING | MISSING | none |
| Request ID | `RequestIDMiddleware`, `X-Request-ID`, sealed window | MISSING | MISSING | MISSING | MISSING | MISSING | none |
| Panic recovery | `RecoveryMiddleware`, sealed window | `UnaryRecoveryInterceptor`, `StreamRecoveryInterceptor`; go-qrdb's own after unseal | go-qrdb's stream handler | MISSING | as gRPC | MISSING | none |
| Request deadline | `TimeoutMiddleware`, 25 s, sealed window | `UnaryTimeoutInterceptor`, 30 s, sealed window | MISSING | MISSING | `UnaryTimeoutInterceptor`, 30 s, and `StreamTimeoutInterceptor`, 5 min, on a node with no network listener | MISSING | none |
| CORS | `CORSMiddleware`, off (no origins are configured) | MISSING | MISSING | MISSING | MISSING | MISSING | none |

## Security headers

`SecurityHeadersMiddleware` sets these headers on every response of the
sealed-window REST listener. The unsealed node does not send them:

| Header | Value |
|--------|-------|
| `Strict-Transport-Security` | `max-age=31536000; includeSubDomains` — only on a request that arrived over TLS |
| `X-Frame-Options` | `DENY` |
| `X-Content-Type-Options` | `nosniff` |
| `X-XSS-Protection` | `1; mode=block` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` |
| `Content-Security-Policy` | `default-src 'self'` |
| `Permissions-Policy` | `geolocation=(), microphone=(), camera=()` |

The headers have no configuration key.

```go
import "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"

handler := rest.SecurityHeadersMiddleware()(yourHandler)
```

## CORS

`CORSMiddleware(allowedOrigins)` answers an `Origin` in the list with:

```
Access-Control-Allow-Origin: <the request's origin>
Access-Control-Allow-Methods: GET, POST, PUT, DELETE, OPTIONS
Access-Control-Allow-Headers: Content-Type, Authorization, X-Request-ID
Access-Control-Max-Age: 3600
```

An origin not in the list gets no CORS headers. An empty or nil list denies
every cross-origin request. `OPTIONS` requests are answered `204 No Content`.

The REST server installs the middleware only when `rest.Config.CORSOrigins`
is not empty. The server binary sets no origins and has no configuration key
for them, so a node serves no CORS headers.

## Rate limiting

A token bucket per source address. It is on by default at 1000 requests per
second per source, with a burst of the same size.

```yaml
server:
  rest:
    rate_limit: 1000   # requests per second per source address
```

| `server.rest.rate_limit` | Effect |
|---|---|
| omitted or `0` | Default limit: `rest.DefaultRateLimit` (1000) |
| positive | That many requests per second, with a burst of the same size |
| `-1` | The global limiter is off; the OAuth2 and self-registration limiters stay on |
| below `-1` | Rejected at config validation |

In Go, `rest.Config.RateLimit` takes the same values: zero resolves to
`rest.DefaultRateLimit`, and `rest.RateLimitDisabled` (`-1`) turns the
limiter off. `Config.EffectiveRateLimit` returns the rate that applies.

- Keyed on the resolved client address (see
  [Client address resolution](#client-address-resolution)). IPv6 sources are
  grouped by /64.
- One budget per client across the quicbaas REST routes, which share one
  limiter instance (`Server.BindRoute`). The routes go-qrdb serves itself,
  such as `/health` and `/v1/barrier/*`, are not limited on an unsealed node.
- The sealed-window listener has a limiter of its own. It always runs at the
  default limit and does not read `server.rest.rate_limit`.
- The bucket map is bounded at 100,000 sources. New sources beyond the cap
  share one overflow bucket.
- Over the limit the answer is `429 Too Many Requests`, error code
  `rate_limited`, `retryable: true`, and `Retry-After: 1`. The Go SDK reports
  it as `errors.CodeRateLimited`, which `errors.IsRetryable` treats as
  retryable.
- `/oauth2/token`, `/oauth2/revoke` and `/oauth2/introspect` share a
  separate limiter of 10 requests per second per transport peer
  (`RateLimitOAuth2ClientAuth`), whatever the global setting. It bounds the
  client-secret key derivation.
- `POST /api/v1/auth/register/begin` has a limiter of its own of 1 request per
  second per transport peer (`RateLimitSelfRegistrationBegin`). It has no
  configuration key.
- Behind a load balancer, list it in `server.trusted_proxies`. If it is not
  listed, every request appears to come from the balancer and all clients
  share one bucket.

```go
handler := rest.RateLimitMiddleware(100)(yourHandler) // 100 requests per second per address
handler := rest.RateLimitMiddleware(0)(yourHandler)   // 0 or less passes every request through
```

```http
HTTP/1.1 429 Too Many Requests
Content-Type: application/json
Retry-After: 1
```

```json
{
  "error": "rate limit exceeded: 100 requests per 1s",
  "code": "rate_limited",
  "request_id": "…",
  "retryable": true
}
```

## Request ID

`RequestIDMiddleware` keeps the request's `X-Request-ID` header, or generates
a UUID when there is none, sets it on the response, and stores it in the
request context. `rest.GetRequestID(ctx)` reads it. It runs on the
sealed-window listener; a response of the unsealed node carries no
`X-Request-ID`.

## Request deadline

`TimeoutMiddleware(timeout)` wraps the handler in `http.TimeoutHandler`. A
handler that runs past the deadline is answered `503 Service Unavailable`
with `{"error":"request timeout after <timeout>","retryable":true}`. A
streaming request (`Accept: text/event-stream`, or `follow=1` / `follow=true`)
has no deadline. The sealed-window listener uses a deadline of 25 seconds; it
has no configuration key. The unsealed node does not run this middleware.

## Panic recovery, logging and metrics

These three run on the sealed-window listener.

- `RecoveryMiddleware(logger)` catches a handler panic, logs it with its stack
  and the request ID, and answers `500 Internal Server Error`.
- `LoggingMiddleware(logger)` logs each request (method, path, remote address,
  request ID) and each response (the same, plus shard ID, status, duration and
  bytes written).
- `MetricsMiddleware()` records Prometheus metrics, labelled with the matched
  route pattern (`unmatched` for no route):

| Metric | Type | Labels |
|--------|------|--------|
| `quicbaas_http_requests_total` | Counter | method, path, status |
| `quicbaas_http_request_duration_seconds` | Histogram | method, path |
| `quicbaas_http_requests_in_flight` | Gauge | — |

## Middleware order

The sealed-window REST listener applies the global middleware in this order:

1. `ClientIPMiddleware`
2. `TracingMiddleware`
3. `RequestIDMiddleware`
4. `SecurityHeadersMiddleware`
5. `RecoveryMiddleware`
6. `LoggingMiddleware`
7. `MetricsMiddleware`
8. the sealed-window gate, while the barrier is sealed
9. `CORSMiddleware`, when origins are set
10. `TimeoutMiddleware`, when a deadline is set
11. `RateLimitMiddleware`

On the unsealed node, go-qrdb authenticates and authorizes the request first.
A quicbaas route then runs `ClientIPMiddleware`, `RateLimitMiddleware` (unless
`rate_limit` is `-1`), the projection of the caller's identity, and the body
limit, in that order.

## Client address resolution

`ClientIPMiddleware` resolves the client address once per request. The rate
limiter, tracing and the OAuth2 audit records use that one value. The request
log records the transport peer (`RemoteAddr`), and the OAuth2 and
self-registration limiters are keyed on it.

- By default it is the transport peer (`RemoteAddr`). `X-Forwarded-For` and
  `X-Real-IP` are ignored, so a caller cannot choose its own address.
- When the peer is in `server.trusted_proxies` (CIDRs or bare addresses), the
  client those headers name is used instead.
- The sealed-window listener does not read `server.trusted_proxies`; it always
  uses the transport peer.

## Checking a deployment

While the node is sealed, on the node itself:

```bash
curl -ksI https://127.0.0.1:8443/health
```

The response carries every header in the
[security headers](#security-headers) table. The same request to an unsealed
node returns none of them; set them on the load balancer if browsers reach the
node.
