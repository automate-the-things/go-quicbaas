### Changed

- The sandbox, mount and network policy types moved from `pkg/orchestration` to `pkg/policy/sandbox`, `pkg/policy/mount` and `pkg/policy/network`; the evaluators of the agent policy kinds and the tenant policy provider moved to `pkg/orchestration/policy` (#3811).
- The docker/podman container runtime moved from `pkg/orchestration` to `pkg/container/execruntime` and the container reaper to `pkg/container/reap`. `sdk/go/orchestration` keeps its names (#3811).
