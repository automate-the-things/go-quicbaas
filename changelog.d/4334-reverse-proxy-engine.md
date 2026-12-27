### Added

- **The reverse-proxy engine is in go-quicbaas (go-quicbaas#4334).**
  `sdk/go/reverseproxy` offers the engine that was go-trusted-platform's
  `pkg/proxy`: routes by host and path prefix, backend pools, and reload while
  running. The host supplies the caller checks, backend trust, audit record and
  traffic count. No node serves declared routes with it yet.
