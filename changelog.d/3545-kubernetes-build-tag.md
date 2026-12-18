### Added

- **The shared `kubernetes` build tag is in place (go-quicbaas#3545).** The
  new `pkg/kubernetes` package gates the CRI endpoint and the Kubernetes
  adapters. They are off by default. Without the tag, `kubernetes.Require`
  returns a descriptive `ErrNotBuilt` error, and no `k8s.io` module is linked
  into a shipped binary. Building with `GO_BUILD_TAGS=kubernetes` compiles
  them in. The unit model, key release, policy and image encryption are never
  behind the tag. `make integration-test-kubernetes-build-tag` checks this.
