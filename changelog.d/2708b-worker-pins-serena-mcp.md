### Fixed

- The worker image builds again: serena 2.1.0's tool environment no longer overrides mcp below 2, which broke `serena --version` with "No module named 'mcp.server.mcpserver'"; `SERENA_DEPENDENCY_FLOORS` now floors only filelock (#2708).
- The worker image's opencode version checks, in the build and in the image probe, accept the `opencode vX.Y.Z` form that opencode 2.x prints (#2708).

### Changed

- The worker toolchain moves to gh v2.106.1, Node v26.14.0, uv 0.13.12, opencode v2.4.4, Claude Code 2.1.336 and Codex 0.174.0 (#2708).
