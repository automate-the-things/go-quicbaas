# Plugin providers

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists.

## Scope

Providers that sit behind a network protocol and hold only their own credentials (DNS-01 and DNS zone providers, notification channels) are to be supplied by a plugin through a small contract per provider type. Key stores that hold the daemon's keys, verifier evidence formats, seal strategies, authentication factors and storage engines stay build-time registrations and are not plugins.

## On main

- `pkg/notify` defines the interface `Channel` for a notification channel. Two types implement it: `SlackChannel` in `pkg/notify` and `NotifyChannel`, over Signal, in `pkg/signalbridge`. No command and no daemon constructs either one. There is no webhook or mail channel.
- `pkg/inference` keeps a registry of inference providers by name. An adapter compiled into a build registers there with `Register`, which `sdk/go/inference` re-exports; no adapter in this repository does.
- There is no provider point, and no provider can be supplied from outside the build.

## Acceptance

This feature is done when all of the following hold.

A DNS-01 or notification provider implemented by a plugin passes the same suite as the built-in providers of its type

The extension host offers a provider point for each safe class, as data: the class, its contract, its suite and the publisher classes allowed; a layer above registers its own points through `sdk/go`. A provider plugin is a verified publisher's and is admitted only with a counted result of its class's suite. It receives its own credential and the request, and never a key, a stored secret or a tenant's plaintext. A secret-store provider is admitted only with custody class `provider-envelope`; a request to register a key-store, seal-strategy, verifier-format or storage provider is refused with a typed error

A provider is chosen by configuration by its plugin id; a core flow that calls one treats `extension unavailable` as the provider's failure and retries by its own job

Key custody by another system is reached only through go-xkms `kmip-backend` or an appliance running go-xkms; no custody protocol is added here

A DNS provider plugin implements go-xkms's provider contract for record sets (go-xkms `dns01-provider-tags`). The contract and the cloud providers' code are written once, in go-xkms, and a first-party DNS provider plugin is that code behind the plugin protocol; row `dns` chooses the provider per trusted domain

Mail is a notification provider. `quicbaas.smtp` sends, from the tenant's mail sender address (`trusted-domains`), and is compiled in, because it must reach any mail server; `quicbaas.smtpd` receives as a sandboxed plugin, and its port is the host's listener (`plugin-ingress`)

Notification is one provider point. Its contract and its exported suite are the point's. Slack and a signed webhook are built-in providers; `quicbaas.smtp` and `quicbaas.signal` are plugins of ours. A channel is chosen by its name or plugin id. A tenant's channels are the tenant's own setting, written by its administrator, with their credentials in the tenant's own secret store; the operator's configuration file sets the system tenant's channels and the default offered to a new tenant, which its administrator accepts or not. There is no second registry of channels. No cloud SDK is linked for notification: a cloud's messaging service is reached by SMTP or a webhook

Seam: go-xkms's DNS-01 provider suite, re-exported through `sdk/go`

Depends on `plugin-host`, `plugin-capabilities`, `plugin-conformance` and `plugin-ingress`

Plan: [plans/3577.md](../plans/3577.md)
