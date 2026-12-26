### Added

- **SDLC: a binding's hook settings are enforced before review
  (go-quicbaas#2368).** The daemon sends work back when the binding's format
  commands change a file, when a lint command fails, or when the fix for an
  issue with a bug label changes, deletes or renames away a test the base branch
  holds. Format and lint commands must be in the operator's allowlist
  (`orchestration.verification_commands`); a task whose binding names one that
  is not is parked before a worker starts. An unset setting runs nothing.
