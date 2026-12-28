# WebSocket — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Feature folder: `docs/websocket/`.

You cannot connect to QuicBaaS over WebSocket. The code exists, but the server
does not listen for it and no setting turns it on. A WebSocket URL on any
QuicBaaS port fails.

## What to use instead

Use messaging channels over a served transport. These commands register a
subscription; they do not print messages:

```bash
quicbaas msg subscribe orders     # a channel
quicbaas msg watch orders/        # key changes under a prefix
```

See the [messaging guide](../messaging/user.md).

## FIPS 140-only mode

WebSocket stays unavailable under `GODEBUG=fips140=only` even for a program that
embeds the package: the WebSocket handshake needs SHA-1, which that mode
refuses.
