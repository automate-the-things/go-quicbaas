### Changed

- A messaging channel, its subscriptions and its messages belong to the tenant of the caller that made them. Two tenants can each have a channel of one name. A call on a channel or a subscription of another tenant answers as if it did not exist, and lists and statistics count the caller's tenant only. A call that carries no tenant is refused (#4338).
- A mapping of the watch bridge names the tenant its channels belong to in `messaging.watch_bridge.mappings[].tenant_id`; without it they belong to the system tenant (#4338).
- Creating a task over REST, or through a `task.created` hook event, for a tenant other than the caller's is refused (#4338).
- Message deduplication starts afresh after the upgrade: the records written before it name no owner, so they are not read (#4338).
