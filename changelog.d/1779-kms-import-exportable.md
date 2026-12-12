### Fixed

- KMS `ImportKey` and `UnwrapKey` honour the request's `Exportable` flag, so
  an imported or unwrapped key requested as exportable can be exported, and
  `ExportKey` refuses one that is not with `ErrForbidden`. The go-xkms backend
  keeps its own exportability record per key in its key-name store, written
  when the key is created or imported and dropped when it is deleted, so the
  answer survives a restart; `ExportKey` reads it and refuses with
  `ErrForbidden` when it cannot. Before, the flag reached only the quicbaas
  metadata and every imported key was treated as not exportable. The REST,
  gRPC and MCP handlers that import through `KMSManager.ImportKey` pass the
  flag too (#1779).
