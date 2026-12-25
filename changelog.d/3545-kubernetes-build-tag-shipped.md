### Changed

- **The kubernetes-build-tag row of the SPEC is shipped (go-quicbaas#3545).**
  The CRI endpoint and the Kubernetes adapters compile only under the
  `kubernetes` build tag, and a shipped binary links no `k8s.io` module.
