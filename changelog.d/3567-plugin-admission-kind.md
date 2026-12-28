### Added

- The policy kind `plugin-admission`: a signed document says which plugin
  packages the platform admits, by publisher, transparency-log entry,
  provenance, SBOM, isolation class, scope and tenancy. It is put and read
  with the policy document operations on every transport. With no document
  written only packages signed for a release key of the build are admitted;
  this build lists no release key yet, so it admits none (#3567).
