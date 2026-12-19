### Fixed

- The Go SDK reports a policy as enabled on every network transport unless its spec, the response or its `spec_yaml` sets `enabled: false`: gRPC reads `spec.enabled` from `spec_yaml`, and REST and MCP treat an absent `enabled` as true. A policy created from `spec_yaml` alone no longer comes back with `Enabled=false` while its rules are enforced (#1689).
