### Fixed

- A node removed from the cluster's platform shard is no longer trusted as a
  client CA: the remaining members drop its published platform CA bundle from
  their listeners' client CAs on their next refresh, and the shard leader
  deletes the bundle. The client-CA set is now refreshed in the background
  instead of on the TLS handshake path (#3390).
