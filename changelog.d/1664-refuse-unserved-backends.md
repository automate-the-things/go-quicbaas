### Fixed

- A config that names the `symmetric` or `phone` backend in `kms.backend` or `crypto.*` is now refused at validation with the reason, instead of failing later at startup (#1664).
