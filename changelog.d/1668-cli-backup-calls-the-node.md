### Fixed

- `quicbaas backup` over gRPC now calls the node: create, list, restore,
  delete and verify send their request to the node and report the node's
  answer, and a failed call is not retried. Earlier versions reported
  success over gRPC without sending any request, so a backup made that way
  does not exist on the node and must be made again (#1668).
- `quicbaas backup create` reports the compression and encryption the node
  reported, and sends them only when their flag is given. `--encrypt-key` on
  create is refused, because the node encrypts with its own
  `backup.encryption_key`. `quicbaas backup restore` refuses `--skip-existing`
  and `--point-in-time`, which the node does not carry out; nothing is
  restored (#1668).
