### Fixed

- **A finished service job no longer keeps node capacity reserved (#3537).**
  A placement whose release failed once, or whose instance exited while its
  run concluded, was never released, so its CPU and memory stayed reserved
  on the node. The release is now repeated.
