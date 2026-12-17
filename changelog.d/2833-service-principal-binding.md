### Changed

- **Platform tasks bind the service principal themselves
  (go-quicbaas#2833).** The embedded datastore refuses calls that carry no
  identity. Each platform task now binds the platform's service principal at
  its own entry point: the catalog, the scheduler, workflow rehydration, the
  OIDC signing store, the cluster CA, the backup storage, the vector boot
  load, and the effective-permission read at token issuance. No shared
  helper binds callers on their behalf, so calls made on behalf of a user
  keep that user's identity.
- **The service principal holds only the permissions its tasks use.** Each
  permission in the list names its task, and a test pins the exact list.
  The certificate-thumbprint user lookup, the admin topology read, the
  vector write and compaction operations, and the watch, lease and lock
  operations were removed.
