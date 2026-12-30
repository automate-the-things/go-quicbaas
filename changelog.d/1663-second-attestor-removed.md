### Removed

- The container runtime of the fleet node agent has no attestor of its own: the unused one in `internal/containerruntime`, its register constant and its start and stop hooks are gone. A measured launch is measured in one place, `pkg/orchestration`, which extends one register once (#1663).
