# The repository's toolchain pins, the only copy; the Makefile, the devcontainer and the worker image read them.

# The Go toolchain the projects this factory builds pin in their go.mod.
GO_VERSION := 1.27.5

# The Go Cryptographic Module every FIPS artifact is built with (GOFIPS140): the
# module of NIST certificate 5581. It follows the certificate, not the newest
# release, so neither name ends in _VERSION: the currency check asks upstream for
# a newer release of every *_VERSION pin. FIPS_MODULE_RECORD is what
# `go version -m` shows for a binary built with it; scripts/check-fips-module.sh
# refuses an artifact that shows anything else. Change the two together.
FIPS_MODULE := v1.26.0
FIPS_MODULE_RECORD := v1.26.0-cd900eea

# golangci-lint pin.
GOLANGCI_VERSION := v2.16.0
# gosec pin; an unpinned gosec changes findings without a commit.
GOSEC_VERSION := v2.31.0
# Pins the tool; govulncheck fetches its database at run time.
GOVULNCHECK_VERSION := v1.11.0
# Serena, the semantic code-retrieval MCP server, and gopls, the Go language server it drives.
SERENA_VERSION := v2.1.0
GOPLS_VERSION := v0.25.0
# Dependency floors for the Go tools the worker image ships, so `trivy image` finds no fixable CVE in them.
GO_TOOL_DEPENDENCY_FLOORS := github.com/go-jose/go-jose/v4@v4.1.9 github.com/klauspost/compress@v1.21.0 golang.org/x/crypto@v0.62.0 golang.org/x/mod@v0.44.0 golang.org/x/net@v0.65.0 golang.org/x/text@v0.45.0 golang.org/x/tools@v0.54.0 google.golang.org/grpc@v1.86.0
# trivy, which `make security` ends with.
# The toolchain image and the trusted-firmware variant build trivy from source with their Go and the floors: the release binary carries Go 1.27.4 and x/net v0.62.0; the checksums stay for `make install-trivy`.
TRIVY_VERSION := v0.77.0
TRIVY_SHA256_X86_64 := c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6
TRIVY_SHA256_AARCH64 := fd74c0251b136a68532f1cdbe38c3a52c2da1b4f11b0b81f643babfbc36ca595
# The devcontainer base image by multi-arch index digest; change it with GO_VERSION.
GO_IMAGE_DIGEST := sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c
# Workflow linting: actionlint skips every SC rule without shellcheck; the shellcheck SHA-256s change with its version.
ACTIONLINT_VERSION := v1.7.12
# buf, which `make proto-breaking`, `make proto-lint` and `make proto-format` run.
BUF_VERSION := v1.76.0
# Held at v0.11.0: v0.12.0 adds SC2337 (grep -q in a pipe under pipefail), which
# it reports in the CI-template run blocks of ci.yml and automerge.yml; bump with
# the template release that fixes them. The currency check accepts the pin only
# while v0.12.0 is shellcheck's latest release.
SHELLCHECK_VERSION := v0.11.0
SHELLCHECK_SHA256_X86_64 := 8c3be12b05d5c177a04c29e3c78ce89ac86f1595681cab149b65b97c4e227198
SHELLCHECK_SHA256_AARCH64 := 12b331c1d2db6b9eb13cfca64306b1b157a86eb69db83023e261eaa7e7c14588
SHELLCHECK_HELD_RELEASE := v0.12.0
# OpenTofu, for the node module and its tests; test/integration/Dockerfile names the same version.
# The toolchain image builds it from source at the tag's commit with GO_TOOL_DEPENDENCY_FLOORS: the release binary links vulnerable modules.
OPENTOFU_VERSION := v1.13.14
OPENTOFU_COMMIT := 6e8f8389e3dfe6eeb1f3857676b126144b25c640
# The released cloud image the node module's cloud-init tests boot under QEMU, with the SHA-256s of the publisher's SHA256SUMS for that release.
NODE_CLOUD_IMAGE_RELEASE := noble/release-20261213
NODE_CLOUD_IMAGE_NAME := ubuntu-24.04-server-cloudimg
NODE_CLOUD_IMAGE_SHA256_X86_64 := ce8aacfc51dca2628edf87901336f21d0443bb9961d8523e727f33d76c2c77e2
NODE_CLOUD_IMAGE_SHA256_AARCH64 := ea34206e23c020547e9545654f3ac9369bfd6e02b5d29e0686b143a14cbe73a7
# opencode, the ACP agent CLI the worker image carries; the SHA-256s of its release tarballs change with its version.
OPENCODE_VERSION := v2.7.0
OPENCODE_SHA256_X86_64 := da3079ad0a80fa2c4c751ac5a14e1d6f7877f2529cbc417a039fe563e7171c60
OPENCODE_SHA256_AARCH64 := 15ed34ebf68256a86b808ccbd99d32e9ab654186487c06d8199acb662edb498a
# gh, the GitHub CLI the worker image carries.
GH_VERSION := v2.108.0
GH_SHA256_X86_64 := 09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e
GH_SHA256_AARCH64 := 46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02
# gitleaks, the credential scanner the worker image carries for the ai-native diff guard; the version CI runs.
# The image builds it from source with GO_TOOL_DEPENDENCY_FLOORS: the release binaries link vulnerable modules.
GITLEAKS_VERSION := v8.30.1
# protoc, so a project with .proto files regenerates code inside the worker image.
PROTOC_VERSION := 37.1
PROTOC_SHA256_X86_64 := 46f17ec11a31c78aee697c1e588924b8a3c85d72ffbd10690f6b617a331e4bd8
PROTOC_SHA256_AARCH64 := 9a7af4dd2e1fbfd72d84cf8c98733198d0aae28966871e57dca5e90236cc7462
# protoc-gen-go and protoc-gen-go-grpc, each `go install`ed at its own pin.
PROTOC_GEN_GO_VERSION := v1.36.12
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
# Dependency floors for Serena's Python tool environment, applied through `uv tool install --overrides`.
SERENA_DEPENDENCY_FLOORS := filelock>=4.2.1

# Node.js, for the agent CLIs and the npm-installed language servers; npm itself is a build tool, removed from the image.
NODE_VERSION := v26.15.1
NODE_SHA256_X86_64 := 382e7f8a496c242fcfa2063d23d7904cb5b0629a6cb059e26548f047511e41ae
NODE_SHA256_AARCH64 := 47740c479c839dec174bfffccda8207540211c4d33031759fa168472f2fa6420
NPM_VERSION := 12.2.3
# npm in the toolchain image bundles a node-tar with known vulnerabilities, so the image replaces it with this one; the pins go when an npm release bundles tar 8.
NPM_TAR_VERSION := 8.2.3
NPM_TAR_SHA256 := 6daf1985a393659648aa9a3a7d845fb5157f88cb511437a943008ccecae65ea8
UV_VERSION := 0.14.0
UV_SHA256_X86_64 := 5ef099434875a9c9178db4c6d058b829f9b0619aaf9258ee38dec848acc216b9
UV_SHA256_AARCH64 := 8c02faed8eca1fba99194a9ee56c4795ff78d894bb28559cc2898257d7a88fef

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
RUST_ANALYZER_VERSION := 2026-12-28
RUST_ANALYZER_SHA256_X86_64 := 2611c78a21cddfc3f7e8755783b1d984b81f4cf23f5cfec70a4f3a0378429578
RUST_ANALYZER_SHA256_AARCH64 := 8c44f363581353a47fe8d8f200548ee98526015c9e0d9e40480ef83a434c4a77
MARKSMAN_VERSION := 2026-12-18
MARKSMAN_SHA256_X86_64 := 17fefa47545f798cea8b92fe28a4a1e12c9bde016035c0f040a9cca363ca2f84
MARKSMAN_SHA256_AARCH64 := 63ee15f8e766cdc1dc9546a15755077af7adf02b46777eb3b579e9ad1b79e7d0
# The JDK, Debian's headless package at this major.
OPENJDK_MAJOR := 21
