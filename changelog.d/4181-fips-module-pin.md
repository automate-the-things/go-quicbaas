### Changed

- The FIPS binaries, the FIPS fleet agent and the FIPS image are all built with one pinned module, and the release stops if a FIPS artifact does not record it or a standard artifact records any. Built on the Go Cryptographic Module v1.26.0, NIST certificate 5581, run in its approved mode. The README, the guides and the help texts say this and nothing more. (#4181)
