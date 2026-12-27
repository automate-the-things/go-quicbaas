### Changed

- A messaging channel, its subscriptions and its messages belong to the tenant of the caller that made them. Two tenants can each have a channel of one name. A call on a channel or a subscription of another tenant answers as if it did not exist, and lists and statistics count the caller's tenant only. A call that carries no tenant is refused (#4338).
