### Added

- The policy kind `plugin-admission`: a signed document says which plugin
  packages the platform admits, by publisher, provenance, SBOM, isolation
  class, scope and tenancy. Every package needs a verified signature and a
  proved transparency-log entry, and no document waives either. A document is
  put and read with the policy document operations on every transport. With no
  document written only packages signed for a release key of the build are
  admitted; this build lists no release key yet, so it admits none (#3567).
- The isolation floors of `plugin-admission`: a container for every publisher,
  and a confidential VM for a system plugin of any other publisher on shared
  nodes. A document raises a floor and never lowers one, and a plugin whose
  units run as a bare process is refused (#3567).
