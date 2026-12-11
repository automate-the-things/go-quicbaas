# Plugin host

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

The extension host is the one front door for every plugin surface: it mounts what a manifest declares under the plugin's namespace on every transport and proxies each call to the plugin's unit. A plugin has no listener of its own that a caller can reach. The contract is [engineering.md](engineering.md).

## Acceptance

A plugin's declared gRPC services, routes and tools are served on every transport under its namespace, authenticated, authorized, rate-limited and audited by the host; the plugin's own listener is unreachable from outside its unit's policy; a stopped plugin answers a typed unavailable error and the host stays healthy

An extension point is data registered with the host: an id, a contract, a level, a scope and the provider classes allowed; go-trusted-platform registers its points through `sdk/go` and has no host of its own. Request-path hooks (admission webhooks, custom authorizers, storage interceptors) are refused: no extension point is offered for them

The handshake, the proxy rules, health and configuration delivery are the extension host contract ([plugin-host/engineering.md](../plugin-host/engineering.md)); every call into a plugin carries a deadline and a circuit breaker, and the host's start never waits on a plugin

Seam: go-qrdb `module-runtime-surface` adds and removes the surface while the node serves

Depends on `plugin-manifest`, `plugin-namespace`, `unit-supervision` and `system-units`
