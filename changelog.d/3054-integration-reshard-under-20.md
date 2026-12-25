### Changed

- CI: the integration suite runs in eighteen shards in place of eight, each
  sized by measured test time to about 10 minutes of tests or less: the cli
  package in seven shards (cli-1 to cli-7), iam and secrets in two each, split
  by test file, and core, rest1 and rest2 split by package. On a
  GitHub-hosted runner every integration shard starts at once (four at a time
  stays the limit on a self-hosted runner). Every test still runs in exactly
  one shard (#3054, #3482).
