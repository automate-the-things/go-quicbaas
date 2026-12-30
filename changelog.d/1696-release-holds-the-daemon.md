### Fixed

- `make release` packs the daemon (`quicbaasd`) beside the client (`quicbaas`) in the archive of each platform, and writes `checksums.txt` with the SHA-256 of every archive. It packed only the client, with no checksums (#1696).
