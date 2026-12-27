### Changed

- CI: a push to main whose commit already has a successful merge queue
  run with a green CI Gate and Integration tier gets the verdict `proven`
  and skips the test jobs; CI Gate passes on that proof. A proof that
  cannot be read runs the full tier, and the nightly run is never proven.
  The new `pr-closed.yml` workflow (the shared template, v1) cancels a
  closed pull request's queued and running runs that its run-name names
  (#3212).
