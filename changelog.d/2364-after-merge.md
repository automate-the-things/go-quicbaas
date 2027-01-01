### Added

- `pkg/sdlc` has the step that follows a merge. For each pull request the
  factory armed and the forge merged, it records the new head of main, deletes
  the branch when the merge holds all of its work, closes the issues the forge
  left open, moves them to the merged label and drops the merge record. When
  work is missing, it keeps the branch and comments on the pull request once.
  The daemon does not call this step yet. (#2364)
