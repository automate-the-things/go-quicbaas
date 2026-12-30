### Changed

- **Creating a federated account link takes its own permission,
  federation:link (go-quicbaas#1665).** The built-in Admin role holds it, so a
  tenant's administrator can link accounts in its own tenant. `tenants:create`
  no longer allows it, so a custom role that relied on that grant needs the
  new permission. Unlinking an account is unchanged.
