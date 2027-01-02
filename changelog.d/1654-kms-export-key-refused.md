### Fixed

- **A KMS key export is refused until it can return the key.** `ExportKey`
  answered with a new random value, wrapped under the wrapping key, and wrote a
  successful export to the audit record. That value was not the key the request
  named. An export that passes every check now fails with `ErrNotImplemented`
  and the reason, on every transport and in `quicbaas kms key export`, and the
  audit record holds a failed export (#1654)
