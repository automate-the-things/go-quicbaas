### Removed

- The Make targets `deploy-dev`, `deploy-staging` and `deploy-prod` are gone: each applied a directory under `deployments/kubernetes` that the repository never held. Deploy with `kubectl apply -k deployments/kubernetes`, as `docs/deployment/kubernetes.md` describes (#1696).
