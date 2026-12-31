### Added

- **go-qrdb's vector service answers on the Unix socket of a node without
  network serving (go-quicbaas#1670).** The 20 `qrdb.v1.QRDBService/Vector*`
  RPCs were refused there. They now resolve through the node's scoped
  registry, so each tenant reaches only its own namespaces, and each takes the
  permission go-qrdb declares for it. A call that names no tenant is refused.
  They are refused while the node is absent or sealed.
