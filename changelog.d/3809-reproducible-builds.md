### Added

- `scripts/release-build.sh` builds one release leg (linux or darwin, amd64 or arm64, standard or FIPS) as a function of the commit alone: `-trimpath`, `-buildvcs=false`, `CGO_ENABLED=0` and every Go setting that changes the output fixed, and the version stamped with the commit's full hash and time. `make repro-check` builds every release binary target of a commit twice on one machine, from two exports in different paths, umasks, time zones and locales, the second compiling from an empty build cache, and fails naming each file that differs or holds a builder's checkout path, home or host name; `scripts/repro-leg.sh` builds one leg and `scripts/repro-compare.sh` compares two, so CI can run the legs in separate jobs. `make test` shows that the comparison fails, naming the binary, when the build time is put back to the clock. No workflow runs the double build yet (#3809).

### Changed

- `make` builds stamp the build time that `quicbaasd version`, `quicbaas version` and `GET /api/v1/version` report with the commit's time in UTC, and the commit with its full hash; they were the clock's time and a short hash (#3809).
- The published `quicbaasd` and `quicbaas` binaries, linux and darwin, standard and FIPS, are now built by `scripts/release-build.sh` in one digest-pinned Go image that cross-compiles every leg, without QEMU. They report the commit's time as their build time; it was the clock's (#3809).
