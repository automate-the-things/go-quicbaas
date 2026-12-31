### Fixed

- **An unknown name in `kms.enabled_backends` is refused.** Validation of the
  configuration now returns an error that names the first entry that is not a
  backend type. Before, a misspelt name was dropped with no error (#1654)
