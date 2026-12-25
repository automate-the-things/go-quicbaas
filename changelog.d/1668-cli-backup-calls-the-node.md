### Fixed

- `quicbaas backup` over gRPC now calls the node: create, list, restore,
  delete and verify send their request to the node and report the node's
  answer, and a failed call is not retried. Earlier versions reported
  success over gRPC without sending any request, so a backup made that way
  does not exist on the node and must be made again (#1668).
- `quicbaas backup create` and `restore` refuse, on every transport, the
  options the node does not carry out, instead of printing them as if they
  applied. Create refuses `--compression`, `--encryption`, `--encrypt-key` and
  the storage flags; restore refuses `--skip-existing`, `--point-in-time`,
  `--encrypt-key` and the storage flags. The node uses its own backup
  settings. Scripts that pass these flags must drop them (#1668).
- `quicbaas backup create` reports the compression and encryption the node
  reported (#1668).
- `quicbaas backup delete` fails when the node reports that it did not delete
  the backup; it used to exit 0 (#1668).
