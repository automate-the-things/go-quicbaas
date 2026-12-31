### Added

- **A check that a merged branch lost no work** (#2364). For each path a merged
  pull request changed, `CheckLostWork` compares the git object ID at the tip of
  the branch with the one in the merge commit, and returns each path that is
  missing, differs, or was deleted on the branch and is still there. When it
  cannot tell, it answers an error, so that the branch is kept. The file list of
  GitHub, Gitea and GitLab now carries each entry's object ID.

### Fixed

- A directory listing that reaches GitHub's cap of 1,000 entries is an error
  (#2364). It was returned as if it were complete.
