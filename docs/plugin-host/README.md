# Plugin host

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists.

## Scope

The extension host is the one front door for every plugin surface: it mounts what a manifest declares under the plugin's namespace on every transport and proxies each call to the plugin's instance over the plugin channel, the one route between a sandboxed plugin and anything else. A plugin has no listener a caller can reach. The contract is [engineering.md](engineering.md).

## On main

- `pkg/pluginingress` is the listener of [engineering.md](engineering.md#11-ingress) §11. Neither quicbaasd nor the node agent uses it yet.
- `pkg/pluginset` holds `NotCompiledError`, the answer for an in-process plugin whose build tag is off.
- The build tag `quicbaas_plugin_host`, the plugin channel, the handshake and the proxy do not exist.

## Acceptance

This feature is done when all of the following hold.

A plugin's declared gRPC services, routes and tools are served on every transport, each in its own protocol, under its namespace and from the descriptor set in its package, authenticated, authorized, rate-limited and audited by the host; the plugin's services are reachable only through the host; a stopped plugin answers a typed unavailable error and the host stays healthy

The plugin channel is a Unix socket in an in-memory directory that exists only inside that instance's sandbox: made when the instance starts, gone when it stops, with no name on the node. Calls in both directions use it; the instance has no network interface and opens no port. On it the host serves the platform's ordinary public API to the plugin's own service principal; there is no plugin-only API. Three checks precede every call served: the kernel's report of who connected is that instance, mutual TLS with the instance's certificate, and the grant (`plugin-capabilities`). In a virtual machine a relay inside the guest carries the bytes over the hypervisor's private channel; TLS still ends in the plugin

An instance's key is generated inside its sandbox or guest and never leaves it, and its certificate lives one hour. On an attested node the certificate is issued only when the node's attestation is good and its measurement log holds that instance's launch, and the daemon and the instance trust each other only across a connection bound to attestation. A tenant's policy may require attestation for every plugin it enables; an instance on an ordinary node is then refused for that tenant

The sandboxed-plugin host is compiled under build tag `quicbaas_plugin_host` and is off in configuration by default; a binary built without the tag has no plugin channel and no code that opens one

An extension point is data registered with the host: an id, a contract, a level, a scope and the provider classes allowed; go-trusted-platform registers its points through `sdk/go` and has no host of its own. Request-path hooks (admission webhooks, custom authorizers, storage interceptors) are refused: no extension point is offered for them

The channel, the handshake, the proxy rules, health and configuration delivery are the extension host contract ([engineering.md](engineering.md)); every call into a plugin carries a deadline and a circuit breaker, and the host's start never waits on a plugin

Acceptance: a reference plugin's service answers on all six transports and on none after it stops; tests show that a second process on the node cannot reach an instance's socket, that a connection with another instance's certificate is refused, and that a build without the tag has no channel

Seams: go-qrdb `plugin-contract` (`plugin.v1` on the channel) and `module-runtime-surface`, which adds and removes the surface while the node serves; go-xkms `attested-workload-identity` (through `unit-identity`), `attested-peer` and `attested-caller-gate`; go-trusted-platform `plugin-unit-isolation` supplies isolation classes `vm` and `confidential-vm`

Depends on `plugin-manifest`, `plugin-namespace`, `container-runtime`, `unit-isolation`, `unit-identity`, `unit-supervision` and `system-units`
