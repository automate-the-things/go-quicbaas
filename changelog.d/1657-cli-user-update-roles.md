### Fixed

- **`quicbaas iam user update --roles` now replaces the user's roles.** It
  assigns the listed roles the user lacks, then revokes the roles that are
  not listed, and prints the user as the server then holds it. An empty list
  is refused. Before, the command reported success and changed nothing.
  (#1657)
