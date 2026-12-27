### Added

- The toolchain image carries buf, built from source at the new `BUF_VERSION` pin, so the gates can run `make proto-breaking` (#3527).

### Fixed

- `make install-buf` installs buf at `BUF_VERSION`, the version the toolchain image carries, and replaces an installed buf of another version (#3527).
