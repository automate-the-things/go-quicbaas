### Fixed

- The Signal bridge reports a rate-limited server request as `rate_limited`.
  Every method of `signalbridge.HTTPTransport`, the pre-key upload among
  them, returned an HTTP 429 as an error of the kind `transport`, so a
  caller that read only the outer error could not tell it from a failed
  connection. The outer error now keeps the kind of the error it wraps
  (#4069).
