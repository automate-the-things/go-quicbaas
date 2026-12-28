### Removed

- **Breaking:** the Go SDK has no MinIO backend type: `BackendTypeMinio` and
  `AdminBackendTypeMinio` are gone. The numbers of the other types do not
  change, and a backend that an older server reports as `minio` reads as
  unspecified. Migration: use the S3 type with the `endpoint` setting of the
  server (#4184).
