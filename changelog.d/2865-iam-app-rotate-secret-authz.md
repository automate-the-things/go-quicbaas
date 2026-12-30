### Security

- IAM: rotating an app's client secret takes `tenants:update` on REST, gRPC and MCP (`quicbaas_iam_app_rotate_secret`), the self-scoped grant a tenant's Admin holds, so a tenant's Admin rotates the secret of its own app (#2865).