### Added

- **The worker image refuses an `ai-native` violation when the worker
  commits.** Four root-owned hooks refuse a change to a protected path, a
  planted credential, an unformatted or lint-failing change, and a bug fix that
  edits a test the base branch holds. Claude Code also runs the first and the
  last before each edit. The runner turns the hooks on, and hands them their
  settings, only on an `ai-native` project, where the repository's own hooks still
  run after them. A worker of any other project commits as before. The image
  gate proves that each hook refuses, and does not promote an image without
  them. The daemon's own checks are unchanged and stay the proof (#2368).

### Changed

- **The commit the daemon makes for a worker runs no git hook**, under every
  profile. A repository's own `pre-commit` or `commit-msg` no longer refuses
  that commit, which ended the attempt; the daemon's checks still judge it
  (#2368).
