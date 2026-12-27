### Added

- Every push to `main` whose CI run passes publishes an `-alpha` pre-release with no hand step. `release-on-push.yml` tags the tested commit with the next `-alpha` version (the highest `v*` tag with PATCH bumped, and the `sdk/go` module tagged in lockstep) and dispatches `release.yml` for that tag, which now also runs on `workflow_dispatch`. A commit that already carries a `v*` tag is not tagged again, and the tag push never moves an existing tag (#3846).
