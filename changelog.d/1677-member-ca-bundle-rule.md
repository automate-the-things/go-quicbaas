### Fixed

- A member-CA bundle with a damaged block, a certificate that is not a signing
  CA, or text outside its certificates is refused whole, by the server and by
  `fleet deploy` (#1677).
- `fleet deploy --local --preflight` no longer reports success when the build
  cannot check the node certificate names (#1677).
