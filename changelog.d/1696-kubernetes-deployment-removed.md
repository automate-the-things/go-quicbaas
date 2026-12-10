### Removed

- **Kubernetes deployment (#1696).** The Kubernetes manifests in
  `deployments/kubernetes/`, their guide, the `deploy-dev`, `deploy-staging`
  and `deploy-prod` make targets and the minikube integration targets are
  removed; the project ships no Kubernetes deployment.
  `quicbaasd node --discovery` no longer lists `kubernetes`, which was an
  alias for `static` (an unrecognised value still falls back to `static`),
  and the unread `discovery.kube_config` setting is gone. Run the 3-node
  cluster as `docs/deployment/production-checklist.md` describes.
