### Fixed

- The node-package integration tests build the released image once per run and
  share it, in place of one build per test, and `make integration-test` gives
  the package the 30 minutes of its own make target. Under the general limit
  of 10 minutes a loaded runner stopped the package while its tests were still
  passing (#3522).
