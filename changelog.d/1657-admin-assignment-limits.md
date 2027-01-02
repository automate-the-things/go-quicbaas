### Fixed

- An admin assignment keeps its limits. Impersonation honours the user scope of
  an assignment, and the Go SDK returns the stored denied permissions and
  resource scopes on every transport. The SDK refuses a limit no server stores
  instead of dropping it. `quicbaas iam admin assignment` sends
  `--denied-permissions`, and `update` refuses `--role`, which it used to ignore
  (#1657).
- A gRPC update of an admin assignment with an `update_mask` changes only the
  fields the mask names. Without a mask it changes the fields that are set, and
  always `active`: a client that leaves `active` out deactivates the assignment
  (#1657).
- An update of an admin assignment with an empty tenant list is refused, for a
  caller of the system tenant too. It used to give the assignment the scope of
  the system tenant (#1657).
- Upgrade the servers before the Go SDK and the CLI. They send what changed in
  the `update_mask`, which an older server ignores: it reads the absent `active`
  as `false`, so an ordinary gRPC update deactivates the assignment (#1657).
