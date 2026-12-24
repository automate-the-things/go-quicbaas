### Added

- Web UI: the Messaging view subscribes to a channel (key prefix, PUT/DELETE event types, delta mode), lists the subscriptions created in the session and unsubscribes them after a confirm, shows the service stats summary, and a View Stats action shows a channel's subscribers, messages published and dedup stats; the TypeScript SDK gains `messaging.subscribe()`, `messaging.unsubscribe()`, `messaging.getStats()`, `messaging.getChannelStats()` and `messaging.getDedupStats()` (go-quicbaas#3017).
