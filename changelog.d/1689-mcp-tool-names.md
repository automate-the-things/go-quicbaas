### Fixed

- Go SDK: six verbs that failed over MCP with "tool not found" now call the
  tool the server registers and return their typed response: Crypto
  `GenerateDataKey`, `GenerateWrappedDataKey`, `GenerateHMAC` and
  `GenerateRandom`, ObjectTransfer `FetchObject`, and Secrets `ListVersions`
  (#1689).
