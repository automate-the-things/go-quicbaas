### Changed

- `orchestration.verification_commands` now ships empty (#1688). No
  verification command runs until the operator lists it; a configuration
  that relied on the old default must list `make test`, `make build`,
  `make lint` and `make security` itself.
- The Software Factory worker image carries gitleaks (#1688). Under the
  ai-native profile the daemon scans every pushed diff with it, and a task
  whose worker image lacks it is parked as an operator fault until the image
  is rebuilt with `make build-worker-image`. The scan uses the image's own
  gitleaks configuration and never reads a repository's `.gitleaks.toml` or
  `.gitleaksignore`, and under ai-native a pushed change to either is refused.
- An ai-native binding that names no branching strategy gets `github-flow`
  (#1688). A binding under the profile that names any strategy but
  `github-flow` or `trunk-based`, `gitflow` included, is refused.
