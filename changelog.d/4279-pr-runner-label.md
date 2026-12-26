### Added

- With the repository variable `CI_PR_RUNNER_LABEL` set, a self-hosted CI job of a pull request or of a push to main asks for that runner label beside its pool label, so it cannot take a merge queue runner. Unset or empty, the variable changes nothing; a merge queue run, a GitHub-hosted job and the main-only runners never take it (#4279).
