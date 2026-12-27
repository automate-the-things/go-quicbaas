### Fixed

- **The example programs connect and report failures (go-quicbaas#4069).**
  The example clients take a CA certificate and a token (`-ca-cert`,
  `-token`). The auth, lease and backup examples stop at a failed call and no
  longer print made-up results.
