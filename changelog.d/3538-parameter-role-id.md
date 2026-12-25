### Fixed

- **A service whose role has its own ID can read its parameters at launch
  (go-quicbaas#3538).** The launcher asked for the read with the role's name,
  which the decision point does not resolve, so the launch of a service with
  an ordinary role failed. It now asks with the role's ID, and it refuses the
  read when the service's principal no longer holds the role.
