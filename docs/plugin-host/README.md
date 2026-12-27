# Plugin host

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists.

## Scope

The extension host is the one front door for every plugin surface: it mounts what a manifest declares under the plugin's namespace on every transport and proxies each call to the plugin's instance over the plugin channel, the one route between a sandboxed plugin and anything else. A plugin has no listener a caller can reach. The contract is [engineering.md](engineering.md); the slices are in [plans/3557.md](../plans/3557.md).

## On main

- `pkg/pluginingress` is the listener of [engineering.md](engineering.md#11-ingress) §11. Neither quicbaasd nor the node agent uses it yet.
- `pkg/pluginset` holds `NotCompiledError`, the answer for an in-process plugin whose build tag is off.
- `pkg/pluginhost` holds the build tag `quicbaas_plugin_host` and its check, and nothing else yet. No shipped binary carries the tag.
- `plugin_host.enabled` (default `false`) switches the host on, in the configuration of quicbaasd (environment: `QUICBAAS_PLUGIN_HOST_ENABLED`) and in the config file of the node agent, `quicbaas fleet serve`. With it set, a build without the tag refuses to start; a build with the tag starts and logs a warning that it serves no plugin channel yet.
- The plugin channel, the handshake and the proxy do not exist.

## Acceptance

This feature is done when all of the following hold.

A plugin's declared gRPC services, routes and tools are served on every transport, each in its own protocol, under its namespace and from the descriptor set in its package, authenticated, authorized, rate-limited and audited by the host; the plugin's services are reachable only through the host; a stopped plugin answers a typed unavailable error and the host stays healthy

The plugin channel is a Unix socket in an in-memory directory that exists only inside that instance's sandbox: made when the instance starts, gone when it stops, with no name on the node. The host listens on it and the plugin dials it; calls in both directions use it, each of the host's on a stream of its own that the plugin opened and kept waiting, so the deadline, the cancel and the flow control are the transport's own (the messages are go-qrdb `plugin-contract`'s). The instance listens on nothing, has no network interface and opens no port. On it the host serves the platform's ordinary public API to the plugin's own service principal; there is no plugin-only API. Three checks precede every call served: the kernel's report of who connected is that instance, mutual TLS with the instance's certificate, and the grant (`plugin-capabilities`). TLS on the channel ends in the plugin and in the host that serves the call: a control-plane member for the platform's API, the host on the node for what is served on that node. In a virtual machine a relay inside the guest carries the bytes over the hypervisor's private channel; TLS still ends in the plugin

An instance's key is generated inside its sandbox or guest and never leaves it, and its certificate lives one hour. On an attested node the certificate is issued only when the node's attestation is good and its measurement log holds that instance's launch, and the daemon and the instance trust each other only across a connection bound to attestation. A tenant's policy may require attestation for every plugin it enables; an instance on an ordinary node is then refused for that tenant

The sandboxed-plugin host is compiled under build tag `quicbaas_plugin_host` and is off in configuration by default; a binary built without the tag has no plugin channel and no code that opens one

An extension point is data registered with the host: an id, a contract, a level, a scope, the provider classes allowed and where it is consumed, `cluster` or `node`; go-trusted-platform registers its points through `sdk/go` and has no host of its own. On a node the node agent is the host, on a node that runs no control plane as well; the host is one package, linked into the daemon and into the node agent. It serves the host socket, hands out the providers of `node` points on that node and passes a plugin's session with the platform to a member over the link between nodes (`node-link`). The node agent carries that session's bytes and cannot read or change them: the member ends the TLS, authenticates the instance by its own certificate, checks that its placement record puts that instance on the node whose link carried the session, and authorizes by the instance's own grant; a call context is signed only by a member. Where the node can read an instance's memory (isolation class `node`) it can take the instance's key; in class `confidential-vm` it can neither read a plugin's traffic with the platform nor act in its name. A host on a node holds the signed grant record of each instance placed there and checks a call to a `node` point against it with no call to the control plane. A plugin's services are mounted on the control-plane members only, and a call reaches a ready instance through a member that holds one of its sessions. Request-path hooks (admission webhooks, custom authorizers, storage interceptors) are refused: no extension point is offered for them

The channel, the handshake, the proxy rules, health and configuration delivery are the extension host contract ([engineering.md](engineering.md)); every call into a plugin carries a deadline and a circuit breaker, and the host's start never waits on a plugin

Acceptance: a reference plugin's service answers on all six transports and on none after it stops; tests show that a second process on the node cannot reach an instance's socket, that a connection with another instance's certificate is refused, that the instance listens on nothing, and that a build without the tag has no channel; on three hosts an instance placed on a node with no control plane serves a call that arrived at a member, the node can neither read nor change that traffic, a session that presents an instance's certificate over the link of a node where it is not placed is refused, a slow call does not delay another, and a call to a `node` point is answered on the same node with the control plane unreachable

Seams: go-qrdb `plugin-contract` (`plugin.v1` on the channel), `module-runtime-surface`, which adds and removes the surface while the node serves, and `quic-link`, which serves the API inside a TLS session carried on a stream; go-xkms `attested-workload-identity` (through `unit-identity`), `attested-peer` and `attested-caller-gate`; go-trusted-platform `plugin-unit-isolation` supplies isolation classes `vm` and `confidential-vm`

The plugin's principal is a service principal record, found from the instance certificate and the tenant and accepted on no other transport (`service-principals`)

Depends on `plugin-manifest`, `plugin-namespace`, `container-runtime`, `unit-isolation`, `unit-identity`, `unit-supervision`, `system-units` and `service-principals`; the slices that put the host in the node agent wait on `node-link` and `service-scale`

Plan: [plans/3557.md](../plans/3557.md)
