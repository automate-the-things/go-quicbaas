### Removed

- **Breaking:** the `minio` storage backend, the `minio` build tag, the `WITH_MINIO` make switch and the `MINIO_*` environment variables of `quicbaas backup`. An S3-compatible server is reached by the `s3` provider with its `endpoint`. A configuration, a credentials profile or a `--storage-type` that names `minio` is refused as an unknown backend, with an error that says so. When you move one to `s3`, set `region`, and set `use_path_style: true` if the server does not resolve `<bucket>.<endpoint>` (#4184).

### Changed

- `quicbaas backup` passes `use_ssl` and `use_path_style` of an `s3` credentials profile to the server, and refuses a profile whose `type` is not a storage type (#4184).
