### Changed — BREAKING: a user create names at least one role on every transport

- **Breaking:** gRPC (and the Unix socket), MCP and the embedded transport now
  refuse a user create that names no role, as REST and QUIC already did. An
  absent list, an empty list and a list of blank names are all refused, with
  one typed error (`iam.NoNamedRoleError`) and before anything is written.
  An account with no role is permitted nothing, so such a create made a user
  who could do nothing. A caller that created the user first and assigned a
  role afterwards names the role in the create instead (#1657).
- The MCP tool `quicbaas_iam_user_create` lists `roles` as a required argument
  (#1657).
