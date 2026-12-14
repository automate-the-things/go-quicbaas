### Changed

- The integration runner and node images pin golang:1.27.4-alpine and alpine 3.25.0 by digest, gotestsum is installed at v1.13.0, the integration compose fixtures pull by digest, and a build gate refuses an unpinned FROM, a :latest image or an @latest install there (#3320).
