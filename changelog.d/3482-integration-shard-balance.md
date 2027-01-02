### Changed

- CI: the eighteen integration shards are balanced by measured test time. The
  cluster package is split over three shards (core-1 to core-3) by test file,
  and the secrets package runs whole in a package shard. Every test still runs
  in exactly one shard (#3482).
