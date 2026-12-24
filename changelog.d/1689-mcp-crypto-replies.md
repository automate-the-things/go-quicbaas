### Fixed

- **Crypto calls in the Go SDK over MCP return their results.** `Encrypt`,
  `Decrypt`, `Verify`, `Rewrap`, `EncryptBatch`, `DecryptBatch`, `VerifyHMAC`
  and `Hash` failed over MCP with "invalid response type" after the server had
  done the work, and now return their results. A reply that lacks its
  ciphertext, plaintext, hash, verdict or a batch entry is an error. (#1689)
