# Plugin events

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

Reconcilers and other consumers follow a change feed per kind and per granted prefix. The feed is go-qrdb's watch, offered through the host under the plugin's identity, with a bounded window so a slow consumer never costs the host memory.

## Acceptance

This feature is done when all of the following hold.

A consumer that reconnects with its last revision receives every later change at least once and in order per object; a consumer behind the compaction point receives the compaction error and recovers by list and watch; a stalled consumer never grows host memory past its window

Seam: go-qrdb `watch`

Depends on `plugin-kinds` and `plugin-capabilities`
