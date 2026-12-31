### Added

- The gRPC `PolicyRule` carries its `when` and `unless` conditions, and `CreatePolicyRequest` an optional `enabled` (#1657).
- `quicbaas_iam_policy_create` over MCP accepts structured `rules` with conditions beside `name`, as an alternative to `spec_yaml` (#1657).
- The Go SDK's `iam.Rule` carries `When` and `Unless`, sent over gRPC, MCP and embedded and read back on every transport (#1657).

### Fixed

- A structured policy rule whose condition cannot be stored is refused over gRPC, MCP and embedded, and nothing is stored; before, gRPC and embedded had no field for a condition (#1657).
- A gRPC policy create with `enabled` set to false is refused, because a stored policy is always in force; an absent `enabled` still creates the policy (#1657).
- Lists read from the tenant store, among them the policy list, page in a stable order; before, a walk by offset could repeat an entry and miss another (#1657).
