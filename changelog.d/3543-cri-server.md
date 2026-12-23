### Added

- **The node agent serves a Kubernetes CRI endpoint (go-quicbaas#3543).** `quicbaas fleet serve --cri-endpoint` (`cri_endpoint` in the config file) serves the CRI `runtime.v1` API on a Unix socket, in an agent built with `-tags kubernetes`; any other build refuses to start with it set. This first slice answers `Version`, `Status` and `RuntimeConfig`, and only to root or the agent's own user. Every other call, checkpoint and restore among them, answers `Unimplemented`.
