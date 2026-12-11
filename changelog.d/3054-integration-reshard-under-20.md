### Changed

- CI: the cli integration package runs in six shards (cli-1 to cli-6) in
  place of three, so no integration shard runs more than about 13 minutes of
  tests even on a slow runner, and on a GitHub-hosted runner every
  integration shard starts at once (four at a time stays the limit on a
  self-hosted runner). Every test still runs in exactly one shard (#3054).
