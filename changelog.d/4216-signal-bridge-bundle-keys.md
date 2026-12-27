### Fixed

- **The Signal bridge accepts pre-key bundles as they are published (go-quicbaas#4216).**
  The bridge published 33-byte keys but accepted only 32-byte ones, so no new
  conversation could be opened. It now requires the published form and refuses
  a malformed key with an error.
