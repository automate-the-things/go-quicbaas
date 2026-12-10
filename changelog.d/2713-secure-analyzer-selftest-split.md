### Changed

- CI: the secure-analyzer self-test runs as two parallel merge-queue legs,
  `self-test-planted` (the planted package and the clean tree) and
  `self-test-hardware` (a planted hardware violation fails the hardware-unit
  pass, which `make secure-analyzer` runs), in place of one leg that took 22
  to 31 minutes. `make secure-analyzer-self-test` runs both, and the new
  `make secure-analyzer-hardware` runs the hardware passes alone (#2713).
