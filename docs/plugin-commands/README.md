# Plugin commands

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

A plugin extends the CLI with data, not code: a command table in its manifest (verb, arguments, the API method it calls) that `quicbaas` renders under one fixed command group.

## Acceptance

This feature is done when all of the following hold.

A plugin's command table is rendered under one command group and each command calls the declared API method through the host; no plugin code runs on the caller's machine

The group is `ext`: `quicbaas ext <plugin> <verb>`, where `<plugin>` is the plugin's id or its last component when no other installed plugin shares it. A command's flags are the fields of the method's request; the CLI gets the tables and the descriptors from the server it is connected to. Text a plugin supplies is shown with control characters removed, and a method marked destructive asks for a confirmation the CLI draws

The commands of the first-party plugins `quicbaas.kube` and `quicbaas.delivery` appear this way and no other

Seam: go-trusted-platform `plugin-commands` renders the same table in `platformctl`

Depends on `plugin-manifest` and `plugin-host`

Plan: [plans/3574.md](../plans/3574.md)
