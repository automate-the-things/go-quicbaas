# Plugin providers

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists.

## Scope

Providers that sit behind a network protocol and hold only their own credentials (DNS-01 and DNS zone providers, notification channels) are to be supplied by a plugin through a small contract per provider type. Key stores that hold the daemon's keys, verifier evidence formats, seal strategies, authentication factors and storage engines stay build-time registrations and are not plugins.

## On main

- `pkg/notify` has one built-in notification channel, Slack. No provider can be supplied from outside the build.

## Acceptance

This feature is done when all of the following hold.

A DNS-01 or notification provider implemented by a plugin passes the same suite as the built-in providers of its type

Key custody by another system is reached only through go-xkms `kmip-backend` or an appliance running go-xkms; no custody protocol is added here

Seam: go-xkms's DNS-01 provider suite, re-exported through `sdk/go`

Depends on `plugin-host` and `plugin-capabilities`
