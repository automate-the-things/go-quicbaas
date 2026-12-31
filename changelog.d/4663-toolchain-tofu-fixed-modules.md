### Fixed

- The toolchain image carries OpenTofu 1.13.14, not 1.13.13: it builds OpenTofu from the tag's pinned commit with the image's Go and `GO_TOOL_DEPENDENCY_FLOORS`, as the release binaries of 1.13.13 and 1.13.14 link go-jose v4.1.4, klauspost/compress v1.19.2, x/mod v0.39.0, x/net v0.57.0 and grpc v1.83.1, which have fixed HIGH vulnerabilities. `GO_TOOL_DEPENDENCY_FLOORS` gains `github.com/go-jose/go-jose/v4`. The integration image moves to the 1.13.14 release binary (#4663).
- The OpenTofu binary of the toolchain image carries its release version, v1.13.14, in its Go build information. It read v0.0.0, so the image scan reported GHSA-q7j3-v8qv-22vq, which OpenTofu fixed in 1.12.3, and refused the push (#4663).
