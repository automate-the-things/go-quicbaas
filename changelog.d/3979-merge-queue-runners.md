### Changed

- A merge queue run takes the self-hosted merge-queue runners when `CI_QUEUE_RUNNER_LABEL` is set, instead of always running on GitHub-hosted runners. This relaxes the event rule of #2427. No runner cap applies to it. A merge group that builds a pull request from a fork, or whose pull requests cannot be read, stays on GitHub-hosted runners. The lint job's component contract step gives `go list` 40 minutes instead of 15, because a busy runner can need more than 15 (#3979).
