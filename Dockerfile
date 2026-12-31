# QuicBaaS production image: multi-stage build of a static binary.

# Build arguments
ARG GO_VERSION=1.27.5
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
# gms_pure_go is required: the builder is CGO_ENABLED=0 and go-mysql-server's regex needs cgo otherwise.
# The rest is the server's feature set: without rest the daemon serves no REST routes, health probes included.
ARG BUILD_TAGS="local quic raft rest rag timeseries qrdb_ts vector qrdb_vector iam mcp hashicorpmetrics codec_json codec_yaml codec_toml codec_msgpack codec_bson codec_cbor codec_protobuf gms_pure_go awss3 gcpstorage azureblob minio"

# Stage 1: Build stage
FROM golang:${GO_VERSION}-alpine AS builder

# Install build dependencies
RUN apk add --no-cache git make ca-certificates tzdata file

# Set working directory
WORKDIR /build

# Copy module files first for caching
COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/

# Modules resolve through the module proxy; the gomodauth secret mount is optional.
RUN --mount=type=secret,id=gomodauth \
    set -eu; \
    if [ -f /run/secrets/gomodauth ]; then . /run/secrets/gomodauth; fi; \
    for i in 1 2 3; do go mod download && break; [ $i = 3 ] && exit 1; sleep 15; done

# Copy source code
COPY . .

# Build arguments
ARG VERSION
ARG COMMIT
ARG DATE
ARG BUILD_TAGS

# Build static binaries using downloaded dependencies
RUN CGO_ENABLED=0 GOOS=linux go build -mod=mod -tags "${BUILD_TAGS}" -buildvcs=false \
    -ldflags="-w -s -X github.com/jeremyhahn/go-quicbaas/pkg/version.Version=${VERSION} -X github.com/jeremyhahn/go-quicbaas/pkg/version.BuildTime=${DATE} -X github.com/jeremyhahn/go-quicbaas/pkg/version.GitCommit=${COMMIT}" \
    -o quicbaasd ./cmd/quicbaasd

RUN CGO_ENABLED=0 GOOS=linux go build -mod=mod -tags "${BUILD_TAGS}" -buildvcs=false \
    -ldflags="-w -s -X github.com/jeremyhahn/go-quicbaas/pkg/version.Version=${VERSION} -X github.com/jeremyhahn/go-quicbaas/pkg/version.BuildTime=${DATE} -X github.com/jeremyhahn/go-quicbaas/pkg/version.GitCommit=${COMMIT}" \
    -o quicbaas ./cmd/quicbaas

# Verify static binaries
RUN file quicbaasd && file quicbaas && \
    sh scripts/check-fips-module.sh standard quicbaasd quicbaas

# Stage 2: minimal runtime.
FROM alpine:3.25.1

# Runtime dependencies, patched; the daemon runs worker and train containers through the docker CLI and needs git.
# The build runs both, so an image without them fails here, not at the first SDLC job.
RUN apk upgrade --no-cache && \
    apk --no-cache add ca-certificates tzdata docker-cli git && \
    docker --version && \
    git --version

# Create non-root user
RUN addgroup -g 1000 quicbaas && \
    adduser -D -u 1000 -G quicbaas quicbaas

# Create directories
RUN mkdir -p /data /etc/quicbaas /var/log/quicbaas /var/run/quicbaas && \
    chown -R quicbaas:quicbaas /data /var/log/quicbaas /var/run/quicbaas

# Copy binaries from builder
COPY --from=builder /build/quicbaasd /usr/local/bin/quicbaasd
COPY --from=builder /build/quicbaas /usr/local/bin/quicbaas

# Set ownership
RUN chown quicbaas:quicbaas /usr/local/bin/quicbaasd /usr/local/bin/quicbaas

# Switch to non-root user
USER quicbaas

# Set working directory
WORKDIR /data

# Ports: 8080 REST, 9090 gRPC, 63001-63010 Raft.
EXPOSE 8080 9090 63001-63010

# Health check using CLI
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD quicbaas --address /var/run/quicbaas/quicbaas.sock cluster status || exit 1

# Volume for data persistence
VOLUME ["/data"]

# Default environment variables
ENV QUICBAAS_LOG_LEVEL=info \
    QUICBAAS_LOG_FORMAT=json \
    QUICBAAS_STORAGE_DATA_DIR=/data \
    QUICBAAS_SERVER_UNIX_SOCKET=/var/run/quicbaas/quicbaas.sock

# Entry point - the daemon
ENTRYPOINT ["quicbaasd"]

# Default command: a node from its one configuration file, /etc/quicbaas/config.yaml.
# The first start on an empty /data needs no init and no other step.
CMD ["node", "--config", "/etc/quicbaas/config.yaml"]

# Labels
LABEL org.opencontainers.image.title="QuicBaaS" \
      org.opencontainers.image.description="High-performance distributed key-value database" \
      org.opencontainers.image.vendor="QuicBaaS" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
