# QuicBaaS integration test runner image.

ARG BUILD_TAGS="local quic raft rest rag timeseries vector qrdb_vector iam mcp hashicorpmetrics codec_json codec_yaml codec_toml codec_msgpack codec_bson codec_cbor codec_protobuf gms_pure_go awss3 gcpstorage azureblob minio"

# The Go build cache the builds below start from (#3481): empty here; the
# Makefile passes IT_GOCACHE_DIR in its place as the `gocache` build context
# (CI restores it from the hosted Go cache main saved). It holds compile
# results only: every binary is built from this build's sources.
FROM scratch AS gocache

# Stage 1: build the server binary.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

ARG BUILD_TAGS

RUN apk add --no-cache git make bash ca-certificates gcc musl-dev openssl-dev

WORKDIR /workspace/go-quicbaas

COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/

# Module credentials arrive as a BuildKit secret on tmpfs, sourced for this run only, so the token reaches no layer or command line.
RUN --mount=type=secret,id=gomodauth \
    set -eu; \
    if [ -f /run/secrets/gomodauth ]; then set -a; . /run/secrets/gomodauth; set +a; fi; \
    go mod download

COPY . .

# Remove any stale debug files
RUN rm -f pkg/api/rest/debug_integration.go pkg/api/rest/debug_noop.go || true

# The Go build cache is a BuildKit cache mount, so a rebuild on the same
# builder compiles only the packages whose inputs changed (#3002). It starts
# from the gocache context, so a fresh builder does too (#3481).
RUN --mount=type=cache,id=quicbaas-it-gobuild,target=/root/.cache/go-build \
    --mount=type=bind,from=gocache,target=/tmp/gocache-seed \
    cp -a /tmp/gocache-seed/. /root/.cache/go-build/ && \
    CGO_ENABLED=0 GOOS=linux \
    go build -tags "${BUILD_TAGS}" -buildvcs=false -ldflags "-w -s" -o bin/quicbaasd ./cmd/quicbaasd

# The CLI the tests dispatch through. -n keeps the entries the build above
# wrote to the cache mount.
RUN --mount=type=cache,id=quicbaas-it-gobuild,target=/root/.cache/go-build \
    --mount=type=bind,from=gocache,target=/tmp/gocache-seed \
    cp -an /tmp/gocache-seed/. /root/.cache/go-build/ && \
    CGO_ENABLED=0 GOOS=linux \
    go build -tags "${BUILD_TAGS}" -buildvcs=false -ldflags "-w -s" -o bin/quicbaas ./cmd/quicbaas

# The daemon with the in-process TPM simulator, which the node-package
# tests start as a node with a virtual TPM (#3522). The simulator needs
# cgo; netgo and osusergo keep the pure Go resolver and user lookup of
# the CGO_ENABLED=0 daemon above.
RUN --mount=type=cache,id=quicbaas-it-gobuild,target=/root/.cache/go-build \
    --mount=type=bind,from=gocache,target=/tmp/gocache-seed \
    cp -an /tmp/gocache-seed/. /root/.cache/go-build/ && \
    CGO_ENABLED=1 GOOS=linux \
    go build -tags "${BUILD_TAGS} tpm_simulator netgo osusergo" -buildvcs=false -ldflags "-w -s" -o bin/quicbaasd-tpmsim ./cmd/quicbaasd

# Stage 2: test runtime, the Go toolchain and the built server binary.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa

ARG BUILD_TAGS

LABEL maintainer="Jeremy Hahn"
LABEL description="QuicBaaS integration test runner"
LABEL version="3.0.0"

RUN apk add --no-cache \
    bash \
    coreutils \
    curl \
    wget \
    jq \
    ca-certificates \
    tzdata \
    netcat-openbsd \
    bind-tools \
    git \
    # git-daemon provides git-http-backend for the SDLC e2e test forge.
    git-daemon \
    openssh-keygen \
    # openssh (sshd and the ssh client) for the fleet_enrollment SSH checkout
    # test: its fixture forge runs on this image, so no package is fetched
    # while the test runs (#3575).
    openssh \
    make \
    docker-cli \
    # docker-cli-buildx for the node-package image tests (#3522): they build
    # the released image's runtime stage with --build-context.
    docker-cli-buildx \
    docker-cli-compose

# gotestsum for the test runs. golangci-lint is not installed here: no
# integration test or script runs it, and compiling it from source took over
# two minutes of every CI run's image build (the toolchain image carries it).
RUN go install gotest.tools/gotestsum@v1.13.0

# OpenTofu for the state-backend tests (#3548): the stock release binary,
# pinned and checked against the release's SHA256 sums, so the tests drive the
# http backend exactly as an operator's tofu does. The version is OPENTOFU_VERSION
# of pkg/version/toolchain.mk, whose image builds that release from source.
ARG TARGETARCH
ARG TOFU_VERSION=1.13.14
ARG TOFU_SHA256_amd64=6edc1135bf241ebed97821e0e818fdc0ce4e374e1650af6591002811b3a8b09c
ARG TOFU_SHA256_arm64=e266cf6a58b8e03c4ea49c1a8e56b764864f95ce2235cfbd56bf67478bf112fa
RUN set -eu; \
    arch="${TARGETARCH:-}"; \
    if [ -z "$arch" ]; then \
        case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) arch="$(uname -m)" ;; esac; \
    fi; \
    case "$arch" in \
        amd64) sum="$TOFU_SHA256_amd64" ;; \
        arm64) sum="$TOFU_SHA256_arm64" ;; \
        *) echo "no pinned tofu checksum for $arch" >&2; exit 1 ;; \
    esac; \
    tarball="tofu_${TOFU_VERSION}_linux_${arch}.tar.gz"; \
    curl -fsSL -o "/tmp/$tarball" "https://github.com/opentofu/opentofu/releases/download/v${TOFU_VERSION}/$tarball"; \
    echo "$sum  /tmp/$tarball" | sha256sum -c -; \
    tar -xzf "/tmp/$tarball" -C /usr/local/bin tofu; \
    rm "/tmp/$tarball"; \
    tofu version

WORKDIR /workspace/go-quicbaas

# The tests compile in this stage, so its module cache is filled here.
COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/

RUN --mount=type=secret,id=gomodauth \
    set -eu; \
    if [ -f /run/secrets/gomodauth ]; then set -a; . /run/secrets/gomodauth; set +a; fi; \
    go mod download

COPY . .

# Binaries built in stage 1.
COPY --from=builder /workspace/go-quicbaas/bin/quicbaasd /usr/local/bin/quicbaasd
COPY --from=builder /workspace/go-quicbaas/bin/quicbaasd-tpmsim /usr/local/bin/quicbaasd-tpmsim
COPY --from=builder /workspace/go-quicbaas/bin/quicbaas /workspace/go-quicbaas/bin/quicbaas

# Health check script comes from the project context
COPY test/integration/health_check.sh /usr/local/bin/health_check.sh
RUN chmod +x /usr/local/bin/health_check.sh /usr/local/bin/quicbaasd /usr/local/bin/quicbaasd-tpmsim /workspace/go-quicbaas/bin/quicbaas

# Every integration package's test binary is compiled here, once per CI run,
# into /go-build-cache: the compose stack mounts its empty named volume there,
# so Docker seeds the volume from this layer and each shard only links (#3002).
# The tags and packages are the compose command's Phase 1 set. -exec /bin/true
# runs no test. A compile error does not fail the image: the shard's own run
# reports it against its package. An empty package list (go list failed or
# the filter dropped everything) fails the build: nothing would be pre-built.
# The cache starts from the gocache context (#3481), so on an unchanged
# dependency set only the changed packages compile; CI saves this directory
# from main's image as the next runs' gocache context. Then it takes what stage
# 1 has just compiled (#4661): the same toolchain, module paths and CGO_ENABLED
# give the same cache entries. So that the image holds only what a test uses,
# every copied file is dated two days back, and the entries still that old
# after the test command are deleted: go sets the time of an entry it uses when
# that time is more than an hour old.
ARG PREBUILD_PARALLEL=4
RUN --mount=type=bind,from=gocache,target=/tmp/gocache-seed \
    --mount=type=cache,id=quicbaas-it-gobuild,target=/tmp/gobuild-stage1 \
    set -u; \
    export CGO_ENABLED=0; \
    mkdir -p /go-build-cache; \
    cp -a /tmp/gocache-seed/. /go-build-cache/ || exit 1; \
    cp -an /tmp/gobuild-stage1/. /go-build-cache/ || exit 1; \
    find /go-build-cache -type f -exec touch -d "@$(($(date +%s) - 172800))" {} + || exit 1; \
    tags=$(echo "integration ${BUILD_TAGS}" | tr ' ' '\n' | grep -vx -e rag -e gpu | tr '\n' ' '); \
    pkgs=$(go list -tags "$tags" ./test/integration/... ./cmd/quicbaasd | grep -vE '/(agent|orchestration|orchestration_gpu|rag|embedding|tenantbarrier)$'); \
    if [ -z "$pkgs" ]; then echo "integration test pre-build: go list found no package (tags: $tags)" >&2; exit 1; fi; \
    if GOCACHE=/go-build-cache go test -p "${PREBUILD_PARALLEL}" -tags "$tags" -exec /bin/true $pkgs >/tmp/prebuild.log 2>&1; then \
      echo "pre-built $(echo $pkgs | wc -w) integration test binaries"; \
    else \
      tail -n 40 /tmp/prebuild.log; echo "integration test pre-build failed; each package's run reports its own error"; \
    fi; \
    find /go-build-cache -type f \( -name '*-a' -o -name '*-d' \) -mmin +1440 -delete || exit 1; \
    rm -f /tmp/prebuild.log; mkdir -p /go-build-cache

# GOSUMDB=off and GOINSECURE are deliberately absent; go.sum is the integrity record.
ENV QUICBAAS_TEST_MODE=integration \
    QUICBAAS_LOG_LEVEL=debug \
    QUICBAAS_LOG_FORMAT=text \
    CGO_ENABLED=0 \
    GO111MODULE=on \
    PATH="/workspace/go-quicbaas/bin:/usr/local/bin:${PATH}" \
    TEST_BUILD_TAGS="${BUILD_TAGS}"

# Default command: wait for cluster readiness, then run integration tests.
CMD ["sh", "-c", "echo 'Waiting for cluster to be fully operational...' && /usr/local/bin/health_check.sh && echo 'Starting integration tests...' && echo \"Build tags: integration ${TEST_BUILD_TAGS}\" && go test -v -tags \"integration ${TEST_BUILD_TAGS}\" -timeout 30m ./test/integration/... ./cmd/quicbaasd"]
