### Fixed

- **The gRPC transport serves Secrets GetVersion, SetRotationPolicy and
  GetRotationPolicy** (#3439). The SDK secrets client sent all three, and the
  gRPC transport answered each with `UNIMPLEMENTED` even though the
  SecretsManagement proto and server already served them. The transport's
  handler now calls the SecretsManagement RPCs for them, with the request,
  response and typed errors of the other transports; an enabled rotation
  policy is sent and stored as on every other transport. GetVersion returns
  the version's payload. A version that is not positive, an interval that is
  not a whole number of seconds, and a negative or out-of-range retention
  count are refused as invalid input before they are sent. The
  `pkg/api/grpc` Client gains GetSecretVersion, SetRotationPolicy and
  GetRotationPolicy wrappers with the same checks; an unscheduled policy
  goes out with no next rotation rather than a negative timestamp.
- **A disabled secret refuses every version** (#3439). GetSecretVersion, and
  GetSecret with a version, read the secret's status from its latest
  version: an older version written while the secret was enabled is refused
  with Forbidden, on every transport, until the secret is enabled again.
- **A secret version's `created_at` is the time it was stored** (#3439),
  read from the backend's version record, not the time of the read.
- **Rotation-policy writes keep `rotation_lambda` and never overwrite a
  concurrent write** (#3439). SetRotationPolicy stores the policy with
  `secrets.Manager.StoreVersionIfCurrent`, new, which writes only while the
  version it read is still current and otherwise fails with
  `ErrVersionConflict`; the service retries on a conflict.

### Changed

- **Every versioned secret write takes a per-path write lock** (#3439).
  `secrets.Manager.StoreVersion` (and so Store, Rotate, Rollback and status
  updates) serializes on `secrets/write/<path>` through the configured
  distributed Locker, whose Lock blocks until the lock is free, or a
  process-local mutex without one. A Locker that fails fails the write with
  Unavailable instead of writing unserialized. The lease is 30 seconds; the
  backend write carries no fencing token, so a write stalled past the lease is
  no longer serialized against the next holder.
