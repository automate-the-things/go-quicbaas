### Fixed

- The MCP tools `quicbaas_kms_encrypt`, `quicbaas_kms_decrypt`,
  `quicbaas_kms_key_versions` and `quicbaas_kms_key_status_update` serve the
  keys of the caller's tenant through the KMS and crypto services, and answer
  unavailable when the service is missing. The CLI prints an error with its
  code, as `Error: <CODE>: <message>` (#1654).
