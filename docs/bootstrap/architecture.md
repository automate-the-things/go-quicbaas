# Bootstrap — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

Bootstrap takes an empty data directory to a server that has a barrier, a
certificate authority and one administrator. It also gives a new client a CA
bundle it can trust.

## Parts

| Part | Where it runs | What it does |
|---|---|---|
| `quicbaasd init` | The server host | Checks the operator's choices, runs first boot without listeners, writes the init marker |
| First boot | The daemon, at start | Creates the `system` tenant, the built-in roles and the administrator |
| Sealed window | The daemon, before unseal | Serves only health, status, barrier, officer, ceremony-status and claim operations, plus trust bootstrap and cluster key transport on REST |
| Ceremony | The daemon, driven by `quicbaas init` | Enrols officers, releases certificates and Shamir shares |
| Trust bootstrap | The client, or the daemon on a caller's behalf | Fetches a server's CA bundle over DANE, Noise, SPKI pin or plain HTTPS |

go-qrdb owns the barrier, the ceremony state machine and the generic first-boot
steps. go-xkms owns the certificate authority and the trust-bootstrap library.
QuicBaaS adds the daemon command, the administrator's credential delivery, the
sealed-window rules and the transports.

- Ceremony: [go-qrdb ceremony](https://github.com/automate-the-things/go-qrdb/blob/main/docs/ceremony/architecture.md)
- Barrier: [go-qrdb barrier seal](https://github.com/automate-the-things/go-qrdb/blob/main/docs/barrier-seal/architecture.md)
- Trust bootstrap: [go-xkms trust bootstrap](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/architecture.md)

## From an empty directory to a running server

```mermaid
flowchart TD
    A[quicbaasd init] --> B{barrier strategy}
    B -->|none, disabled, passphrase| C[First boot runs without listeners]
    C --> D[Marker written]
    B -->|shamir| D
    D --> E[quicbaasd start]
    E --> F{barrier sealed?}
    F -->|no| H[First-boot check, then all listeners]
    F -->|yes| G[Sealed window]
    G -->|unseal| H
```

With `shamir`, `quicbaasd init` writes only the marker. The server starts sealed
without a barrier, and first boot runs after the first unseal.

The marker is not required. A daemon started on an empty directory without one
uses its configuration and runs first boot itself.

## The sealed window

A daemon that starts sealed binds its REST and gRPC TCP listeners to
`server.sealed_bind_host` (default `127.0.0.1`), whatever the other bind
addresses say. It also serves the Unix socket; MCP starts after the unseal. One
table, `pkg/api/sealedwindow`, decides which operations answer on every
transport. The [API page](api.md#the-sealed-window) lists them.

## See also

- [Engineering](engineering.md) · [API](api.md) · [CLI](cli.md) · [User guide](user.md)
- [Composition](../composition/architecture.md)
- [Barrier](../barrier/engineering.md#sealed-window-boot)
