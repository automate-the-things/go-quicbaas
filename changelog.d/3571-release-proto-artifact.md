### Added

- A release carries the API protos as `go-quicbaas-protos-<version>.tgz` with its `.sha256`: every API proto, the go-qrdb protos they import and a descriptor set. A plugin in any language compiles against it with no SDK (#3571).
