# The repository's toolchain pins, the only copy; the Makefile, the devcontainer and the worker image read them.

# The Go toolchain the projects this factory builds pin in their go.mod.
GO_VERSION := 1.27.5

# golangci-lint pin. Held at v2.14.0: v2.15.0's errcheck reports discarded
# error-channel receives the tree has not been swept for; bump with that sweep.
GOLANGCI_VERSION := v2.14.0
GOLANGCI_HELD_RELEASE := v2.15.0
# gosec pin; an unpinned gosec changes findings without a commit.
# Held at v2.29.0: v2.30.0 loads a package as its absolute file paths, and
# golang.org/x/tools/go/packages splits a pattern list over 16383 bytes into
# chunks it type-checks apart, so pkg/orchestration (236 files) fails with
# "undefined" errors and `make gosec` exits 2. Bump past the release that fixes it;
# the currency check accepts the pin only while v2.30.0 is gosec's latest release.
GOSEC_VERSION := v2.29.0
GOSEC_HELD_RELEASE := v2.30.0
# Pins the tool; govulncheck fetches its database at run time.
GOVULNCHECK_VERSION := v1.10.0
# Serena, the semantic code-retrieval MCP server, and gopls, the Go language server it drives.
SERENA_VERSION := v2.1.0
GOPLS_VERSION := v0.24.0
# Dependency floors for the Go tools the worker image ships, so `trivy image` finds no fixable CVE in them.
GO_TOOL_DEPENDENCY_FLOORS := github.com/klauspost/compress@v1.20.5 golang.org/x/crypto@v0.61.0 golang.org/x/mod@v0.43.0 golang.org/x/net@v0.65.0 golang.org/x/text@v0.45.0 golang.org/x/tools@v0.53.0 google.golang.org/grpc@v1.85.0
# trivy, which `make security` ends with.
# The toolchain image builds trivy from source with its Go and the floors: the release binary carries Go 1.27.4 and x/net v0.62.0; the checksums stay for `make install-trivy` and the trusted-firmware variant.
TRIVY_VERSION := v0.77.0
TRIVY_SHA256_X86_64 := c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6
TRIVY_SHA256_AARCH64 := fd74c0251b136a68532f1cdbe38c3a52c2da1b4f11b0b81f643babfbc36ca595
# The devcontainer base image by multi-arch index digest; change it with GO_VERSION.
GO_IMAGE_DIGEST := sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c
# Workflow linting: actionlint skips every SC rule without shellcheck; the shellcheck SHA-256s change with its version.
ACTIONLINT_VERSION := v1.7.12
# Held at v0.11.0: v0.12.0 adds SC2337 (grep -q in a pipe under pipefail), which
# it reports in the CI-template run blocks of ci.yml and automerge.yml; bump with
# the template release that fixes them. The currency check accepts the pin only
# while v0.12.0 is shellcheck's latest release.
SHELLCHECK_VERSION := v0.11.0
SHELLCHECK_SHA256_X86_64 := 8c3be12b05d5c177a04c29e3c78ce89ac86f1595681cab149b65b97c4e227198
SHELLCHECK_SHA256_AARCH64 := 12b331c1d2db6b9eb13cfca64306b1b157a86eb69db83023e261eaa7e7c14588
SHELLCHECK_HELD_RELEASE := v0.12.0
# opencode, the ACP agent CLI the worker image carries; the SHA-256s of its release tarballs change with its version.
OPENCODE_VERSION := v2.4.4
OPENCODE_SHA256_X86_64 := c70a43cb2fbbf9724aaba2c7fa47124f5af434f382083fab01508e08ed51c93c
OPENCODE_SHA256_AARCH64 := dabc62db332545a43a8fa176fefd99294527ddf44d882772a6a9b527430a2e9a
# gh, the GitHub CLI the worker image carries. The image installs the release binary as shipped, so
# GO_TOOL_DEPENDENCY_FLOORS does not reach it: before a bump merges, both release binaries at the
# pinned SHA-256s pass push-worker-image's gate (trivy, CRITICAL,HIGH, --ignore-unfixed). v2.108.0
# (Go 1.27.5, golang.org/x/net v0.64.0) passed on 2026-12-17 with trivy v0.77.0: no HIGH or CRITICAL, fixed or not.
GH_VERSION := v2.108.0
GH_SHA256_X86_64 := 09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e
GH_SHA256_AARCH64 := 46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02
# gitleaks, the credential scanner the worker image carries for the ai-native diff guard; the version CI runs.
# The image builds it from source with GO_TOOL_DEPENDENCY_FLOORS: the release binaries link vulnerable modules.
GITLEAKS_VERSION := v8.30.1
# protoc, so a project with .proto files regenerates code inside the worker image.
PROTOC_VERSION := 36.2
PROTOC_SHA256_X86_64 := 121f6c7afe1d4d0e3ea6aab9432038599250134cbf4474cb1167d2c7decd4278
PROTOC_SHA256_AARCH64 := 8b8f18bd2b30346efbc698dd5a73dd7c805f3ef8380f6dfc95c768f3f1852f6a
# protoc-gen-go and protoc-gen-go-grpc, each `go install`ed at its own pin.
PROTOC_GEN_GO_VERSION := v1.36.12
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
# Dependency floors for Serena's Python tool environment, applied through `uv tool install --overrides`.
SERENA_DEPENDENCY_FLOORS := filelock>=4.2.1

# Node.js, for the agent CLIs and the npm-installed language servers; npm itself is a build tool, removed from the image.
NODE_VERSION := v26.14.0
NODE_SHA256_X86_64 := 9d71dc178e15eb59247e7acfc863b1ad501d0c8feffbec81ff775d43cfb0e8f1
NODE_SHA256_AARCH64 := 99064162db575e6a4cf77a6c34ea278b41d535808078766ec6ebd833915e872b
NPM_VERSION := 12.2.3
UV_VERSION := 0.13.13
UV_SHA256_X86_64 := f5721ccf97321af0b405ca7d615a830a332848e3dfb293bcd93e95c829ab37a9
UV_SHA256_AARCH64 := 0fde2c32458c8679c6abfd391a99a3c313527d777859ac2331aa9882bff0aa9e

# The language servers Serena drives, baked into the image.
PYRIGHT_VERSION := 1.1.414
TYPESCRIPT_VERSION := 6.0.3
TYPESCRIPT_LANGUAGE_SERVER_VERSION := 6.1.0
BASH_LANGUAGE_SERVER_VERSION := 5.8.1
YAML_LANGUAGE_SERVER_VERSION := 2.0.0
# Ruby's server, a gem installed against Debian's ruby.
RUBY_LSP_VERSION := 0.26.11
# Release binaries with each architecture's SHA-256; clangd has no aarch64 Linux build, so aarch64 uses Debian's clangd.
CLANGD_VERSION := 23.1.0
CLANGD_SHA256_X86_64 := e53b1a96196095faedb7642cf64964f7fb9ad4a0c1f00dd2c172a3d9dcbafdfd
RUST_ANALYZER_VERSION := 2026-11-30
RUST_ANALYZER_SHA256_X86_64 := 15adb90cfe2abc96b96806de31f644e3230cc47e632c3da9af1912d0f53f1ba7
RUST_ANALYZER_SHA256_AARCH64 := 963b8bbe50952e433ac93d9158050605b6453953aa8ad729d1b6d2930f644fc7
MARKSMAN_VERSION := 2026-02-08
MARKSMAN_SHA256_X86_64 := be5098e8213219269c47fc0d916a66fa31ce0602ec967475c722260aabf26087
MARKSMAN_SHA256_AARCH64 := db8e124527f7f8048e3e6c91821b9c52ef173d92c01e47d221bf1337afd962fb
# The JDK, Debian's headless package at this major.
OPENJDK_MAJOR := 21
