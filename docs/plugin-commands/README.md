# Plugin commands

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A plugin extends the CLI with data, not code: a command table in its manifest (verb, arguments, the API method it calls) that `quicbaas` renders under one fixed command group.

## Acceptance

This feature is done when all of the following hold.

A plugin's command table is rendered under one command group and each command calls the declared API method through the host; no plugin code runs on the caller's machine

Seam: go-trusted-platform `plugin-commands` renders the same table in `platformctl`

Depends on `plugin-manifest` and `plugin-host`
