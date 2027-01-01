### Changed

- The toolchain image replaces npm's bundled node-tar with node-tar 8.2.3, and the worker image moves to opencode 2.7.0 (#4629).
- The opencode reviewer denies opencode 2.7.0's new `opencode_api` permission, so a review session cannot call opencode's own API (#4629).
