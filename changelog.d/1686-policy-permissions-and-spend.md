### Changed

- Policy documents use the permissions `policies:read` and `policies:write`, held by the tenant administrator. A custom role that was granted `policy_documents:*` must be granted the new names.
- A tenant's signed `spend` policy document bounds project admission beside the tenant's own spend limits. A document that cannot be read or verified refuses the admission.
- The key and crypto services refuse the policy signing key by name; the policy document service signs with it. A tenant still reads, verifies with and rotates the key, and retires a generation that was rotated out.
- The REST data key route and the MCP tools for KMS encrypt, decrypt, key versions and key status go through the key and crypto services. `quicbaas_kms_key_versions` lists every version, oldest first, and pages with `limit` and `cursor`; `quicbaas_kms_key_status_update` acts on the one version it names; the data key route binds the wrapped key to the request's `context`.
- The embedded CLI leaves the mode of a data directory it refuses unchanged.
