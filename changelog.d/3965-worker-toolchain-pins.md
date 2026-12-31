### Changed

- The worker image moves to protoc 37.1, opencode 2.6.7, Node.js 26.15.1, uv 0.14.0, gopls 0.25.0, govulncheck 1.11.0, rust-analyzer 2026-12-21 and marksman 2026-12-18, and `GO_TOOL_DEPENDENCY_FLOORS` moves to the latest releases of its modules (#3965).

### Fixed

- gosec, trivy, gopls and gitleaks are resolved again after `GO_TOOL_DEPENDENCY_FLOORS` is applied, so a raised module that imports a new one no longer fails the toolchain image build with "missing go.sum entry" (#3965).
