### Fixed

- **A KMS key created or imported with deletion protection is deleted only
  with force (go-quicbaas#4195).** Without it the delete is refused with a
  failed precondition (HTTP 412), also after a restart.
- **A forced KMS key delete over REST sends force to the server
  (go-quicbaas#4195).**
