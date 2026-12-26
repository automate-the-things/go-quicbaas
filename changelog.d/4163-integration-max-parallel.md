### Changed

- CI: on self-hosted runners the Integration job runs as many shards at once as
  the repository variable `CI_SELF_HOSTED_BIGDISK_DOCKER` counts runners for
  them. The variable is a positive whole number; a value over the number of
  shards counts as that number, and any other value, or none, gives four.
  GitHub-hosted runs keep all eighteen at once (#4163).
