### Changed

- CI: on self-hosted runners the Integration job runs as many shards at once as the repository variable `CI_SELF_HOSTED_BIGDISK_DOCKER` counts runners for them, and four when the variable gives no number; GitHub-hosted runs keep all eighteen at once (#4163).
