### Fixed

- **`quicbaas oauth2 client` and `quicbaas iam app` print what the server
  stored.** Created and updated times are no longer zero over REST.
  `--output yaml` prints YAML with the keys of the JSON output, and
  `iam app update` honours `--output`. An unknown `--output` is refused
  before a client is registered or updated or its secret is replaced; before,
  the new secret was lost. `iam app register` sends `--resource-prefix`,
  `iam app list` shows the auth method in place of a type the server never
  sends, and the `--grant-type` help says that `update` leaves the stored list
  when the flag is omitted. (#1665)
