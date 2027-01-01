# The project's devcontainer: the one image every CI stage runs in.

ARG GO_VERSION
ARG GO_IMAGE_DIGEST

FROM golang:${GO_VERSION}-trixie@${GO_IMAGE_DIGEST} AS base

# The caller's module cache reaches the module fetches as the `goproxy`
# BuildKit secret, never as a build argument: a build argument is recorded in
# the history entry of every RUN in its scope, and the cache's address stays
# out of every layer and history entry (scripts/ci-image-history.sh). The apt
# and npm caches arrive the same way, as the devcache_apt_proxy and
# devcache_npm_registry secrets: each apt RUN writes the proxy into apt.conf.d
# and removes it before the layer ends, and an unset cache leaves the build
# on the public mirrors (go-quicbaas#3162).

ENV GOTOOLCHAIN=local \
    GOPATH=/opt/go \
    GOMODCACHE=/opt/go/mod \
    GOFLAGS=-mod=readonly \
    GOWORK=off \
    PATH=/opt/go/bin:/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    apt-get update; \
    apt-get upgrade -y; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/apt/apt.conf.d/99devcache-proxy; \
    useradd --uid 1000 --user-group --create-home --home-dir /home/dev dev

# CVE-2026-111497: take the fixed libbrotli1 even when the base digest lags it.
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eu; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    apt-get update; \
    apt-get install -y --only-upgrade libbrotli1; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/apt/apt.conf.d/99devcache-proxy

WORKDIR /src
COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum sdk/go/

# Private modules resolve through the gomodauth secret from `make stage-gomodauth`; the token never reaches a layer.
RUN --mount=type=secret,id=gomodauth --mount=type=secret,id=goproxy \
    set -eu; \
    if [ -f /run/secrets/gomodauth ]; then set -a; . /run/secrets/gomodauth; set +a; fi; \
    GO_BUILD_PROXY="$(cat /run/secrets/goproxy 2>/dev/null || :)"; \
    GOPROXY="${GO_BUILD_PROXY:+${GO_BUILD_PROXY%/}|}https://proxy.golang.org"; export GOPROXY; \
    go mod download; \
    (cd sdk/go && go mod download); \
    chmod -R a+rX /opt/go

FROM base AS tools

# The tools build in their own module cache, apart from the project's.
ENV GOMODCACHE=/tmp/tools-mod GOBIN=/opt/tools/bin GOFLAGS= CGO_ENABLED=0

# xz-utils unpacks the shellcheck .tar.xz below; the golang base has no xz.
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends xz-utils; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/apt/apt.conf.d/99devcache-proxy

COPY pkg/version/toolchain.mk /tmp/toolchain.mk

RUN --mount=type=secret,id=goproxy \
    set -eu; \
    pin() { v="$(sed -n "s/^$1 := //p" /tmp/toolchain.mk)"; \
        [ -n "$v" ] || { echo "$1 missing from pkg/version/toolchain.mk" >&2; exit 1; }; \
        printf '%s' "$v"; }; \
    GO_BUILD_PROXY="$(cat /run/secrets/goproxy 2>/dev/null || :)"; \
    GOPROXY="${GO_BUILD_PROXY:+${GO_BUILD_PROXY%/}|}https://proxy.golang.org"; export GOPROXY; \
    go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(pin GOLANGCI_VERSION)"; \
    go install "golang.org/x/vuln/cmd/govulncheck@$(pin GOVULNCHECK_VERSION)"; \
    go install "github.com/rhysd/actionlint/cmd/actionlint@$(pin ACTIONLINT_VERSION)"; \
    # gosec as `make install-gosec` builds it, with the GO_TOOL_DEPENDENCY_FLOORS raised.
    # The floors go to one `go get`, so that a later floor cannot lower an earlier one.
    # The tool is resolved again after its floors: a raised module can import a module go.sum does not have yet.
    gosec_version="$(pin GOSEC_VERSION)"; \
    mkdir /tmp/gosec; cd /tmp/gosec; \
    go mod init build.local/gosec; \
    go get "github.com/securego/gosec/v2/cmd/gosec@${gosec_version}"; \
    floors=""; \
    for floor in $(pin GO_TOOL_DEPENDENCY_FLOORS); do \
        if go list -m "${floor%@*}" >/dev/null 2>&1; then floors="$floors $floor"; fi; \
    done; \
    if [ -n "$floors" ]; then go get $floors; fi; \
    go get "github.com/securego/gosec/v2/cmd/gosec@${gosec_version}"; \
    go build -ldflags "-X main.Version=${gosec_version}" -o "${GOBIN}/gosec" github.com/securego/gosec/v2/cmd/gosec; \
    cd /; rm -rf /tmp/gosec; \
    "${GOBIN}/gosec" -version; \
    # buf from source, as gosec. A floor is applied only when buf resolves to an older version: lowering a module lowers buf.
    buf_version="$(pin BUF_VERSION)"; \
    mkdir /tmp/buf; cd /tmp/buf; \
    go mod init build.local/buf; \
    go get "github.com/bufbuild/buf/cmd/buf@${buf_version}"; \
    floors=""; \
    for floor in $(pin GO_TOOL_DEPENDENCY_FLOORS); do \
        have="$(go list -m -f '{{.Version}}' "${floor%@*}" 2>/dev/null || :)"; \
        if [ -n "$have" ] && [ "$(printf '%s\n%s\n' "$have" "${floor#*@}" | sort -V | tail -n 1)" != "$have" ]; then floors="$floors $floor"; fi; \
    done; \
    if [ -n "$floors" ]; then go get $floors; fi; \
    go get "github.com/bufbuild/buf/cmd/buf@${buf_version}"; \
    go build -o "${GOBIN}/buf" github.com/bufbuild/buf/cmd/buf; \
    cd /; rm -rf /tmp/buf; \
    "${GOBIN}/buf" --version; \
    # trivy from source with the image's Go and the floors: the release binary links Go 1.27.4 and x/net v0.62.0.
    trivy_version="$(pin TRIVY_VERSION)"; \
    mkdir /tmp/trivy; cd /tmp/trivy; \
    go mod init build.local/trivy; \
    go get "github.com/aquasecurity/trivy/cmd/trivy@${trivy_version}"; \
    floors=""; \
    for floor in $(pin GO_TOOL_DEPENDENCY_FLOORS); do \
        if go list -m "${floor%@*}" >/dev/null 2>&1; then floors="$floors $floor"; fi; \
    done; \
    if [ -n "$floors" ]; then go get $floors; fi; \
    go get "github.com/aquasecurity/trivy/cmd/trivy@${trivy_version}"; \
    go build -ldflags "-s -w -X github.com/aquasecurity/trivy/pkg/version/app.ver=${trivy_version#v}" -o "${GOBIN}/trivy" github.com/aquasecurity/trivy/cmd/trivy; \
    cd /; rm -rf /tmp/trivy; \
    "${GOBIN}/trivy" --version; \
    # OpenTofu from its pinned commit with the image's Go and the floors: the release binary links go-jose v4.1.4,
    # compress v1.19.2, x/mod v0.39.0, x/net v0.57.0 and grpc v1.83.1. It builds in its own source tree, because
    # its go.mod replaces hcl/v2 and go-getter (./go-vendor/go-getter, not in the module zip), and a replace
    # counts only in the main module. The flags are those of its release build (release/.goreleaser.yaml).
    tofu_version="$(pin OPENTOFU_VERSION)"; tofu_commit="$(pin OPENTOFU_COMMIT)"; \
    git init -q /tmp/tofu; cd /tmp/tofu; \
    git fetch -q --depth 1 https://github.com/opentofu/opentofu.git "${tofu_commit}"; \
    git -c advice.detachedHead=false checkout -q FETCH_HEAD; \
    [ "$(git rev-parse HEAD)" = "${tofu_commit}" ] || { echo "OpenTofu checkout is not ${tofu_commit}" >&2; exit 1; }; \
    [ "$(cat version/VERSION)" = "${tofu_version#v}" ] || { echo "OpenTofu ${tofu_commit} is not ${tofu_version}" >&2; exit 1; }; \
    # Go stamps the binary with the tag; untagged it reads v0.0.0, and the scan reports advisories the release fixed.
    git tag "${tofu_version}"; \
    floors=""; \
    for floor in $(pin GO_TOOL_DEPENDENCY_FLOORS); do \
        if go list -m "${floor%@*}" >/dev/null 2>&1; then floors="$floors $floor"; fi; \
    done; \
    if [ -n "$floors" ]; then go get $floors; fi; \
    go get ./cmd/tofu; \
    go build -mod=readonly -trimpath -ldflags "-s -w -X 'github.com/opentofu/opentofu/version.dev=no'" -o "${GOBIN}/tofu" ./cmd/tofu; \
    cd /; rm -rf /tmp/tofu /tmp/tools-mod; \
    "${GOBIN}/tofu" version

# The release binaries, each checked against the SHA-256 pinned beside its version.
RUN set -eu; \
    pin() { v="$(sed -n "s/^$1 := //p" /tmp/toolchain.mk)"; \
        [ -n "$v" ] || { echo "$1 missing from pkg/version/toolchain.mk" >&2; exit 1; }; \
        printf '%s' "$v"; }; \
    case "$(uname -m)" in \
        x86_64) arch=X86_64; shellcheck_arch=x86_64 ;; \
        aarch64) arch=AARCH64; shellcheck_arch=aarch64 ;; \
        *) echo "no tool pins for $(uname -m)" >&2; exit 1 ;; \
    esac; \
    shellcheck_version="$(pin SHELLCHECK_VERSION)"; \
    shellcheck_tarball="shellcheck-${shellcheck_version}.linux.${shellcheck_arch}.tar.xz"; \
    curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors -o "/tmp/${shellcheck_tarball}" "https://github.com/koalaman/shellcheck/releases/download/${shellcheck_version}/${shellcheck_tarball}"; \
    echo "$(pin SHELLCHECK_SHA256_${arch})  /tmp/${shellcheck_tarball}" | sha256sum -c -; \
    tar -xJf "/tmp/${shellcheck_tarball}" -C /tmp; \
    install -m 0755 "/tmp/shellcheck-${shellcheck_version}/shellcheck" "${GOBIN}/shellcheck"; \
    rm -rf /tmp/*.tar.* "/tmp/shellcheck-${shellcheck_version}"; \
    "${GOBIN}/shellcheck" --version

FROM base AS toolchain

# jq, make, bash and git for the Makefile's recipes; the golang image carries make, bash, git and gcc.
# libssl-dev because the tests link against libcrypto (-lcrypto).
# QEMU (and its arm64 firmware) because integration-test-node-package boots a
# released cloud image from the node module's cloud-init user data under KVM.
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    case "$(dpkg --print-architecture)" in \
        amd64) qemu="qemu-system-x86" ;; \
        arm64) qemu="qemu-system-arm qemu-efi-aarch64" ;; \
        *) echo "no QEMU package for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    apt-get update; \
    apt-get install -y --no-install-recommends jq xz-utils libnss-wrapper \
        rsync pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev libssl-dev \
        qemu-utils $qemu; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/apt/apt.conf.d/99devcache-proxy

# Node.js and npm from the nodejs.org release tarball at the pkg/version/toolchain.mk
# pin, checked against the SHA-256 pinned beside it, not Debian's older nodejs.
COPY pkg/version/toolchain.mk /tmp/toolchain.mk
RUN set -eu; \
    pin() { v="$(sed -n "s/^$1 := //p" /tmp/toolchain.mk)"; \
        [ -n "$v" ] || { echo "$1 missing from pkg/version/toolchain.mk" >&2; exit 1; }; \
        printf '%s' "$v"; }; \
    case "$(uname -m)" in \
        x86_64) arch=X86_64; platform=linux-x64 ;; \
        aarch64) arch=AARCH64; platform=linux-arm64 ;; \
        *) echo "no pinned node release for $(uname -m)" >&2; exit 1 ;; \
    esac; \
    node_version="$(pin NODE_VERSION)"; \
    tarball="node-${node_version}-${platform}.tar.xz"; \
    curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors -o "/tmp/${tarball}" "https://nodejs.org/dist/${node_version}/${tarball}"; \
    echo "$(pin NODE_SHA256_${arch})  /tmp/${tarball}" | sha256sum -c -; \
    tar -xJf "/tmp/${tarball}" -C /usr/local --strip-components=1 --no-same-owner; \
    rm -f "/tmp/${tarball}" /usr/local/CHANGELOG.md /usr/local/README.md /usr/local/LICENSE; \
    test "$(node --version)" = "${node_version}"; \
    npm --version

# npm bundles node-tar 7, which has known vulnerabilities, and no npm release has the
# fix. This step puts tar 8 in its place, and npm-tar-stream.js gives npm's packages the
# stream interface of tar 7 on top of it. It goes when an npm release bundles tar 8.
COPY build/docker/devcontainer/npm-tar-stream.js build/docker/devcontainer/npm-tar-stream_test.js /tmp/
RUN set -eu; \
    pin() { v="$(sed -n "s/^$1 := //p" /tmp/toolchain.mk)"; \
        [ -n "$v" ] || { echo "$1 missing from pkg/version/toolchain.mk" >&2; exit 1; }; \
        printf '%s' "$v"; }; \
    version="$(pin NPM_TAR_VERSION)"; \
    sha256="$(pin NPM_TAR_SHA256)"; \
    curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors -o /tmp/npm-tar.tgz "https://registry.npmjs.org/tar/-/tar-${version}.tgz"; \
    echo "${sha256}  /tmp/npm-tar.tgz" | sha256sum -c -; \
    rm -rf /usr/local/lib/node_modules/npm/node_modules/tar; \
    mkdir /usr/local/lib/node_modules/npm/node_modules/tar /usr/local/lib/node_modules/npm/node_modules/npm-tar-stream; \
    tar -xzf /tmp/npm-tar.tgz -C /usr/local/lib/node_modules/npm/node_modules/tar --strip-components=1 --no-same-owner; \
    install -m 0644 /tmp/npm-tar-stream.js /usr/local/lib/node_modules/npm/node_modules/npm-tar-stream/index.js; \
    callers="$(find /usr/local/lib/node_modules/npm/lib /usr/local/lib/node_modules/npm/node_modules \
        \( -path /usr/local/lib/node_modules/npm/node_modules/tar -o -path /usr/local/lib/node_modules/npm/node_modules/npm-tar-stream \) -prune \
        -o -type f -name '*.js' -exec grep -qF "require('tar')" {} \; -print)"; \
    [ -n "${callers}" ] || { echo "no file of npm has require('tar'): look at how this npm uses node-tar" >&2; exit 1; }; \
    for caller in ${callers}; do sed -i "s/require('tar')/require('npm-tar-stream')/g" "${caller:?}"; done; \
    node /tmp/npm-tar-stream_test.js /usr/local/lib/node_modules/npm; \
    copies="$(find /usr/local/lib/node_modules/npm -path '*/node_modules/tar/package.json')"; \
    [ "${copies}" = /usr/local/lib/node_modules/npm/node_modules/tar/package.json ] || { echo "npm has another copy of node-tar: ${copies}" >&2; exit 1; }; \
    test "$(node -p 'require(process.argv[1]).version' "${copies}")" = "${version}"; \
    npm --version; \
    rm -f /tmp/npm-tar.tgz /tmp/npm-tar-stream.js /tmp/npm-tar-stream_test.js /tmp/toolchain.mk

# Node 26's global localStorage shadows jsdom's window.localStorage in the web tests.
ENV NODE_OPTIONS=--no-experimental-webstorage

COPY --from=tools /opt/tools/bin/ /opt/go/bin/

# The npm cache, filled from the tracked lock files so every `npm ci` runs offline in CI.
COPY sdk/typescript/package.json sdk/typescript/package-lock.json /tmp/npm-seed/sdk/typescript/
COPY sdk/typescript/svelte-security/package.json /tmp/npm-seed/sdk/typescript/svelte-security/
COPY sdk/javascript/package.json sdk/javascript/package-lock.json /tmp/npm-seed/sdk/javascript/
RUN --mount=type=secret,id=devcache_npm_registry \
    set -eu; \
    export npm_config_cache=/opt/npm-cache; \
    if [ -s /run/secrets/devcache_npm_registry ]; then npm_config_registry="$(cat /run/secrets/devcache_npm_registry)"; export npm_config_registry; fi; \
    (cd /tmp/npm-seed/sdk/typescript && npm ci --ignore-scripts --no-audit --no-fund); \
    (cd /tmp/npm-seed/sdk/javascript && npm ci --ignore-scripts --no-audit --no-fund); \
    rm -rf /tmp/npm-seed /opt/npm-cache/_logs; \
    chmod -R a+rwX /opt/npm-cache

# The stages copy the checkout into /src and run as a non-root uid the image does not know.
RUN set -eu; \
    cd /; \
    rm -rf /src; \
    install -d -m 1777 /src; \
    git config --system --add safe.directory /src

# Offline after the last fetch, and usable as any non-root uid with HOME=/tmp.
ENV GOPROXY=off HOME=/tmp GOCACHE=/tmp/go-build \
    npm_config_cache=/opt/npm-cache \
    npm_config_offline=true \
    npm_config_update_notifier=false
USER dev
WORKDIR /src

# The Go build cache the integration builds start from (#3481): empty here;
# the Makefile passes IT_GOCACHE_DIR in its place as the `gocache` build
# context (CI restores it from the hosted Go cache main saved). It holds
# compile results only: the binaries are built from this build's sources.
FROM scratch AS gocache

FROM base AS integration-build

# The node binaries, built with the tags and flags test/integration/Dockerfile.node uses.
ARG BUILD_TAGS="local quic raft rest rag timeseries vector qrdb_vector iam mcp hashicorpmetrics codec_json codec_yaml codec_toml codec_msgpack codec_bson codec_cbor codec_protobuf gms_pure_go awss3 gcpstorage azureblob minio"
ARG COVER=""

ENV GOPROXY=off CGO_ENABLED=0 GOOS=linux GOCACHE=/root/.cache/go-build

COPY . /src
RUN --mount=type=bind,from=gocache,target=/tmp/gocache-seed \
    set -eu; \
    mkdir -p "$GOCACHE"; \
    cp -a /tmp/gocache-seed/. "$GOCACHE"/; \
    if [ "${COVER}" = "1" ]; then \
        go build -cover -covermode=atomic \
            -coverpkg=github.com/jeremyhahn/go-quicbaas/pkg/server,github.com/jeremyhahn/go-quicbaas/cmd/quicbaasd \
            -tags "coverage ${BUILD_TAGS}" -o /out/quicbaasd ./cmd/quicbaasd; \
    else \
        go build -tags "${BUILD_TAGS}" -ldflags "-w -s" -o /out/quicbaasd ./cmd/quicbaasd; \
    fi; \
    go build -tags "${BUILD_TAGS}" -ldflags "-w -s" -o /out/quicbaas ./cmd/quicbaas

# The Go build cache integration-build left (#3481), which `make
# it-image-gocache` exports for CI to save; it reaches no image.
FROM scratch AS integration-gocache
COPY --from=integration-build /root/.cache/go-build/ /

# The integration image: base plus the node binaries, entrypoint and config.
FROM base AS integration

# The paths the node writes.
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eux; \
    export DEBIAN_FRONTEND=noninteractive; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends netcat-openbsd; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/apt/apt.conf.d/99devcache-proxy; \
    mkdir -p /data /var/log/quicbaas /var/run/quicbaas /etc/quicbaas/certs /covdata; \
    chmod 0777 /covdata

COPY --from=integration-build /out/quicbaasd /out/quicbaas /usr/local/bin/
COPY --chmod=0755 test/integration/node-entrypoint.sh /usr/local/bin/node-entrypoint.sh
# Baked in, not bind-mounted: the host daemon cannot see the job container's workspace.
COPY test/integration/quicbaas.yaml /etc/quicbaas/quicbaas.yaml

ENV GOPROXY=off HOME=/tmp \
    QUICBAAS_LOG_LEVEL=info \
    QUICBAAS_LOG_FORMAT=json \
    QUICBAAS_DATA_DIR=/data

# 8080 REST, 9090 metrics, 50051 gRPC, 4433 QUIC, 63001-63010 Raft.
EXPOSE 8080 9090 50051 4433 63001-63010

USER dev
WORKDIR /data
# The entrypoint derives the Raft member identities from the peers' certificates, then execs the command.
ENTRYPOINT ["/usr/local/bin/node-entrypoint.sh"]
CMD ["/usr/local/bin/quicbaasd", "node"]
