### Added

- IAM: the SDK's `IAM().App().ValidateClient` answers whether a client ID and
  secret are valid, on every transport. gRPC gains `IAMService/ValidateClient`
  and MCP gains `quicbaas_iam_app_validate_client` (#4261).
- IAM: updating an OAuth client with `enabled: false` disables it. A disabled
  client is refused as an unknown one is, at the authorization and token
  endpoints and by the check. The field was refused before (#4261).
