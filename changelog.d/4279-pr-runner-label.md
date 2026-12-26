### Added

- With the repository variable `CI_PR_RUNNER_LABEL` set, a self-hosted CI job of a pull request or of a push to main asks for that runner label beside its pool label, so it cannot take a merge queue runner. Unset or empty, the variable changes nothing; a merge queue run, a GitHub-hosted job and the main-only runners never take it. The self-hosted jobs of a merge queue run now run on the runners that `CI_QUEUE_RUNNER_LABEL` names, as `CI_RUNNER_POOL` places them; without a valid value they stay on GitHub-hosted runners (#4279).
