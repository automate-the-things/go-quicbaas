### Fixed

- The `quicbaas iam` user, tenant and session commands honour `--output`.
  `user create`, `user update`, `tenant create` and `tenant update` refuse an
  unknown format before they write anything, so a mistyped `--output` no longer
  creates a user and loses its one-time invite. `--output yaml` prints YAML
  instead of the table, and `user update` and `tenant update` no longer ignore
  `--output`. `tenant get` and `tenant update` show an unset user limit as
  `unlimited`, as `tenant list` does (#1657).
