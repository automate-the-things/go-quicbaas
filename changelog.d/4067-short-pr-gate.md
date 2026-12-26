### Changed

- **A pull request gets a short CI run; the merge queue runs the full suite
  once (go-quicbaas#4067).** With the merge queue on, a pull request runs
  format, lint, build and the unit tests of the packages it touches. The other
  suites run in the merge queue, and a failure there takes the pull request out
  of the queue. The label `ci:full`, set before a push, runs them on the pull
  request. `docs/testing/ci-coverage.md` has the table of runs and suites.
