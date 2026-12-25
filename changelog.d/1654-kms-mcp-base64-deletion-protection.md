### Fixed

- **The CLI's KMS commands over MCP send and read binary fields as base64
  (go-quicbaas#4193).** Import, unwrap, encrypt, decrypt and export pass the
  exact bytes.
- **A KMS key created or imported with deletion protection is deleted only
  with force (go-quicbaas#4195).** Without it the delete is refused with a
  failed precondition (HTTP 412), also after a restart.
- **A forced KMS key delete over REST sends force to the server
  (go-quicbaas#4195).**
