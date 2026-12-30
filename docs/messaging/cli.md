# Messaging — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The `quicbaas msg` commands. Feature folder: `docs/messaging/`.

All commands take the global flags, such as `--address` and `--transport`, and
`--output table|json|yaml` (default `table`).

| Command | Flags | What it does |
|---------|-------|--------------|
| `msg create-channel <name>` | `--buffer-size` (256), `--max-subscribers` (1000), `--persistent`, `--ttl` (`0s`) | Create a channel |
| `msg delete-channel <name>` | `--force` | Delete a channel and its subscriptions |
| `msg list-channels` | | List the channels |
| `msg channel-info <name>` | | Show one channel and its counters |
| `msg subscribe <channel>` | `--delta`, `--dedup`, `--dedup-skip`, `--filter`, `--buffer-size` (256) | Create a subscription and print its ID |
| `msg unsubscribe <subscription-id>` | `--force` | Remove a subscription |
| `msg list-subscriptions` | `--channel` | Show the number of subscribers for each channel |
| `msg publish <channel>` | `--payload` or `--file`, `--dedup-id`, `--priority` (`normal`), `--ttl` | Publish a message |
| `msg publish-delta <channel>` | `--old` or `--old-file`, `--new` or `--new-file`, `--entity-id`, `--entity-type`, `--dedup-id` | Publish what changed between two states |
| `msg watch <key-prefix>` | `--delta` | Subscribe to the channel `watch:<key-prefix>` and print the ID |
| `msg dedup-stats <channel>` | | Show duplicate counters |

Without `--force`, `delete-channel` and `unsubscribe` ask first.

## What to Know

- `subscribe` and `watch` print a subscription and exit. They do not print
  messages. Use the gRPC call `StreamNotifications` to receive them.
- `watch` gets no key changes today: see
  [architecture.md](architecture.md#the-watch-bridge).
- `--persistent`, the channel's `--ttl`, `--delta`, `--dedup`, `--dedup-skip` and
  `--filter` are stored but do not change delivery.
- `--priority` and the message's `--ttl` are sent as metadata for the receiver.
  The server does not act on them.
- Over gRPC, `publish-delta` publishes the whole new state as one change. Over
  REST it publishes one change for each field that differs.
- The server does not detect duplicates. Over gRPC `dedup-stats` shows zeros;
  over REST it fails with "deduplication is not enabled". `channel-info` reads
  the same counters, so it fails over REST too.

## Example

```bash
quicbaas msg create-channel orders
quicbaas msg publish orders --file order.json
quicbaas msg publish-delta orders --old-file before.json --new-file after.json
quicbaas msg channel-info orders --output json
quicbaas msg delete-channel orders --force
```

## Related

[user.md](user.md) · [api.md](api.md) ·
[All commands](../multiprotocol-api/cli.md)
