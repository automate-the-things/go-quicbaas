### Removed

- **The `qrdb:` config block and the `QUICBAAS_QRDB_*` variables (#1648).**
  go-qrdb under go-quicbaas is embedded only, so `qrdb.transport`,
  `qrdb.address`, `qrdb.unix_socket_path` and `qrdb.tls_*` selected nothing.
  A config file that still carries a `qrdb:` block is refused with
  `RemovedKeyError` naming the `qrdb` key; delete the block. A
  `QUICBAAS_QRDB_*` environment variable, an empty one included, is refused
  the same way, naming the variable; unset it.
