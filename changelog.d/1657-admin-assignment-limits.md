### Fixed

- An admin assignment keeps its limits. An update changes only the fields it
  names, impersonation honours the user scope of an assignment, and the Go SDK
  returns the stored denied permissions and resource scopes on every transport.
  The SDK refuses a limit no server stores instead of dropping it.
  `quicbaas iam admin assignment` sends `--denied-permissions`, and `update`
  refuses `--role`, which it used to ignore (#1657).
