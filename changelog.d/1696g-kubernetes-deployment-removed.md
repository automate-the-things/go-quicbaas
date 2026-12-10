### Removed

- **Kubernetes deployment (#1696).** The Kubernetes manifests in
  `deployments/kubernetes/`, their guide `docs/deployment/kubernetes.md` and
  the tests that read them, the `deploy-dev`, `deploy-staging` and
  `deploy-prod` make targets and the minikube integration targets are
  removed; go-quicbaas is not deployed on Kubernetes.
  `quicbaasd node --discovery` no longer lists `kubernetes`, which was an
  alias for `static` (an unrecognised value still falls back to `static`),
  the unread `discovery.kube_config` setting is gone, and
  `quicbaas secrets fetch --help` no longer shows a Kubernetes
  `initContainers` example. The `--auth k8s` mode of `quicbaas secrets` is
  unchanged.
