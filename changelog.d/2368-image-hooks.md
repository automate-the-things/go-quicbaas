### Added

- **The worker image refuses an `ai-native` violation when the worker
  commits.** Four root-owned hooks refuse a change to a protected path, a
  planted credential, an unformatted or lint-failing change, and a bug fix that
  edits a test the base branch holds. Claude Code also runs the first and the
  last before each edit. The runner hands the hooks their settings only on an
  `ai-native` project; without settings they do nothing. The image gate proves
  that each hook refuses, and does not promote an image without them. The
  daemon's own checks are unchanged and stay the proof (#2368).
