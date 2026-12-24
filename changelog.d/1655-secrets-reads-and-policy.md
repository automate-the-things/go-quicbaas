### Fixed

- **Secrets: rollback, paging, expiry, watch and store answer truthfully**
  (#1655).
  - A rollback reports the version it stored, which is the version a following
    read returns. It reported the target version plus one.
  - `ListSecrets` and `GetSecretsByPrefix` honour `cursor` and return
    `next_cursor`. The limit and `total_count` count only secrets the caller
    may read. A cursor the service did not return is refused.
  - A secret past its `expires_at` is not returned by a read of any version, a
    list, a prefix read or a watch, and is not rotated. An `expires_at` in the
    metadata that is not an RFC 3339 time is refused.
  - A watch with a non-zero `start_version` is refused. It was ignored.
  - A new value stored over a secret with a rotation policy keeps the policy
    and the spec it generates values from. The policy was dropped.
