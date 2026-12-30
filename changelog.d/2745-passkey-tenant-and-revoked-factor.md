### Security

- The MCP passkey tools (`quicbaas_iam_webauthn_credentials_list`,
  `quicbaas_iam_webauthn_credential_delete`,
  `quicbaas_iam_webauthn_credentials_delete_all`) now act only in the
  caller's tenant: a `tenant_id` naming another tenant is refused with a
  cross-tenant error, as REST and gRPC already do. The identity-link tools
  carry the same guard (#2745).
- Registering a passkey whose credential belongs to one of the user's own
  revoked factors no longer completes: the revoked factor does not count as
  holding the credential, so the registration is refused and the credential
  it wrote is rolled back (#2745).
