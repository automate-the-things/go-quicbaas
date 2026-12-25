# Plugin events

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Reconcilers and other consumers follow a change feed per kind and per granted prefix. The feed is go-qrdb's watch, offered through the host under the plugin's identity, with a bounded window so a slow consumer never costs the host memory.

## Acceptance

A consumer that reconnects with its last revision receives every later change at least once and in order per object; a consumer behind the compaction point receives the compaction error and recovers by list and watch; a stalled consumer never grows host memory past its window

A plugin follows its own kinds, its own data, and any built-in kind for which its grant holds the `watch` permission. `Watch` is a verb of the descriptor API and of every kind in the kind table, for every client, and a feed delivers only what a read of the same object would return to the same caller

The window is go-qrdb's buffer per watcher; the host adds no buffer, and the consumer keeps its revision

Seams: go-qrdb `watch`, `namespace-scoped-grants`

Depends on `plugin-kinds`, `plugin-capabilities`, `native-descriptor` and `iac-contract`

Plan: [plans/3563.md](../plans/3563.md)
