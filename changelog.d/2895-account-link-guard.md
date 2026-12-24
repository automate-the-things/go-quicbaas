### Fixed

- Federated account linking is guarded on both the explicit link and the link by email at login (#2895):
  - Only administrators (the new `federation_linking:manage` permission) can enable account linking on a provider.
  - A provider that allows linking must list its allowed email domains. The verified email's domain must equal a listed domain exactly: domains are compared in their IDNA (punycode) form, lowercased, and sub-domains are not allowed unless listed.
  - Linking is refused for the tenant owner, for an account holding any role whose permissions include an administrative permission (decided from the permissions, not the role name), and for an account with a second factor: a verified TOTP secret, a WebAuthn credential, a PIV or mTLS certificate, or recovery codes. A node that cannot read WebAuthn credentials refuses every link.
  - A login that links an account is refused when its federated role sync would grant an administrative permission.
  - An explicit link requires the provider's verified email to be the account's email address.
  - Every refused link is audited with its reason, and every link written is audited with the account and provider subject joined.
  - Linking is also refused for an account with an active factor in the user-factor store (factors added through the auth-factor service), and when that store cannot be read. The gRPC transport refuses any explicit allowed email domain list, an empty one included, since its provider messages cannot carry it.
