### Removed

- **Breaking:** the gRPC enum `quicbaas.objectstorage.v1.BackendType` has no
  `BACKEND_TYPE_MINIO`; its number, 5, and its name stay reserved. A
  `CreateBackend` that sends 5 is refused for its missing backend type, where
  it made an S3 backend before. Migration: send `BACKEND_TYPE_S3` with the
  `endpoint` setting of the server (#4184).
