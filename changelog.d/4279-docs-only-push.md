### Changed

- A push to main that changes documentation only (`docs/`, `changelog.d/`, a top-level `*.md`, any `README.md`) runs only the docs checks: CI's preflight and Lint jobs. The signature, CodeQL and toolchain image workflows do not start, and such a push tags no release. Any doubt about what the push changed runs everything (#4279).
