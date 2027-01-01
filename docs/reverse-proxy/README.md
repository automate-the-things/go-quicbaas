# Reverse proxy

> **Status: NORMATIVE** · Last verified: 2027-01-01
> In progress. Only the part under [On main](#on-main) exists. Plan: [4334](../plans/4334.md).

## Scope

One reverse proxy for the HTTP routes a service declares, with a certificate for each host. Its engine is one package, `pkg/reverseproxy`, which a host outside this repository takes through `sdk/go/reverseproxy`.

## On main

- The engine. It matches a request by exact host and then by the longest path prefix (a path with a `.` or `..` segment has no route), balances over the backends of a pool in turn, and serves HTTP/1.1 and HTTP/2. A listener with TLS serves TLS 1.3 only.
- A certificate for each host. It is chosen by the server name of the handshake, and a name no route serves is refused there. See [user.md](user.md).
- A tenant for a route, its pool and its connections, and the client ranges a route is open to. See [user.md](user.md#give-a-route-to-a-tenant).
- `Reload` replaces the routes and pools while it runs. A pool that did not change keeps its open connections; a refused configuration changes nothing. A changed listener takes effect at the next start.
- No node runs the engine yet, so a declared route is not served.

## What a host supplies

The engine imports no other package of this repository or of the platform. A host passes these in `Deps`:

| Field | What it does | Without it |
|---|---|---|
| `Auth` | Checks the caller of a route whose `auth.mode` is not `public`. It may report the checks it can make (`CapabilityReporter`) | A configuration with such a route is refused; so is a route that asks for a check the chain does not report, and a public route that asks for any |
| `Trust` | Supplies the TLS configuration for the backends of a pool that names a trust class | A configuration with such a pool is refused, also when `Trust` returns no TLS configuration for the class |
| `ServerTLS` | Ends TLS on the listeners. One whose highest version is below TLS 1.3 is refused | Without `Certificates` too, only public routes are accepted, and they are served without TLS |
| `Certificates` | Supplies the certificate for the server name of each handshake, with a signer for its key | `ServerTLS` chooses the certificate, and the engine refuses no name. A configuration with a route that names a tenant is refused |
| `Meter` | Counts the traffic of a tenant: all of a listener that names it (`Listener`), and each connection to one of its hosts on a listener that names none (`Conn`) | A configuration with such a listener or route is refused |
| `Dial` | Opens every connection to a backend, and is told the tenant of the pool | The engine dials from its own network. A configuration with a pool that names a tenant is refused |
| `Audit` | Receives an event for each refusal, each error, each request with no route, and each caller that passed its check | Events are dropped |
| `Logger` | Receives log lines | The process's default logger is used |

If the meter refuses a listener or returns none, the engine does not start. If it refuses a connection or returns none, the handshake fails. So a tenant's traffic is never served uncounted.

The engine removes `X-Forwarded-Client-Cert` and every `X-TP-` header from each request it receives, also where the name has `_` for `-`. It sets them again only from the identity `Auth` returned, so a backend can trust them.
