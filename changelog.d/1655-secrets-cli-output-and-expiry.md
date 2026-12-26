### Fixed

- `secrets` commands print YAML for `--output yaml`, with the same keys and
  values as the JSON output; they printed plain text (#1655).
- `secrets get` prints a value that is not a JSON object instead of failing:
  as base64 in JSON and YAML, and unchanged with `--output raw` (#1655).
- `secrets put --ttl` is stored on REST, QUIC and MCP as it was on gRPC. The
  MCP tool `quicbaas_secrets_store` reads `expires_at` and refuses one that is
  not RFC 3339 (#1655).
