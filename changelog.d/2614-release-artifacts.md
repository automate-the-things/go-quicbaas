### Fixed

- A prerelease publishes its FIPS daemon image as `<version>-fips`, no longer under the standard image's tag. A release fails when a checksum file is missing, and the macOS binaries are built with the same tags as the Linux ones. (#2614)
