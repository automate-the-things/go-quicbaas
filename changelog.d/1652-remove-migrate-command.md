### Removed

- The `quicbaas migrate` command group (start, status, cancel), which
  copied keys between stores the CLI built. QuicBaaS has one datastore,
  the embedded go-qrdb node, so there is nothing to migrate between
  (#1652).
