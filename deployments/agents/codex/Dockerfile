# Codex agent container: Alpine, Node.js, the codex CLI, gopls and Serena; non-root, workspace at /workspace.

# Build gopls binary in an isolated Go stage
# The pins: every version this image installs, never "latest", so the published
# tag names one build. Each default is the pin in
# deployments/agents/software-factory-worker/versions.lock (CODEX_VERSION) or
# pkg/version/toolchain.mk (GOPLS_VERSION, SERENA_VERSION, UV_VERSION and the
# dependency floors); a build with no
# build arguments (docker-compose.yml) installs them, and the buildgate
# TestAgentImageDockerfilesPinned holds the defaults to the pins.
ARG CODEX_VERSION=0.174.0
ARG GOPLS_VERSION=v0.24.0
ARG SERENA_VERSION=v2.1.0
ARG UV_VERSION=0.13.13
ARG GO_TOOL_DEPENDENCY_FLOORS="github.com/klauspost/compress@v1.20.5 golang.org/x/crypto@v0.60.0 golang.org/x/mod@v0.43.0 golang.org/x/net@v0.63.0 golang.org/x/text@v0.44.0 golang.org/x/tools@v0.53.0 google.golang.org/grpc@v1.85.0"
ARG SERENA_DEPENDENCY_FLOORS="filelock>=4.2.1"

FROM golang:1.27.5-alpine AS gopls-builder
ARG GOPLS_VERSION
ARG GO_TOOL_DEPENDENCY_FLOORS
# gopls is built in a throwaway module: each GO_TOOL_DEPENDENCY_FLOORS module
# already in its graph is raised to its floor, and golang.org/x/tools is held
# at the version the gopls pin requires.
RUN set -eu; \
    if [ -z "${GOPLS_VERSION:-}" ] || [ -z "${GO_TOOL_DEPENDENCY_FLOORS:-}" ]; then \
        echo "GOPLS_VERSION and GO_TOOL_DEPENDENCY_FLOORS are required build arguments." >&2; \
        exit 1; \
    fi; \
    mkdir -p /tmp/build-gopls; \
    cd /tmp/build-gopls; \
    go mod init build.local/gopls; \
    go get "golang.org/x/tools/gopls@${GOPLS_VERSION}"; \
    held="$(go list -m -f '{{.Version}}' golang.org/x/tools)"; \
    floors=""; \
    for floor in ${GO_TOOL_DEPENDENCY_FLOORS}; do \
        if go list -m "${floor%@*}" >/dev/null 2>&1; then floors="$floors $floor"; fi; \
    done; \
    if [ -n "$floors" ]; then go get $floors; fi; \
    go mod edit -replace "golang.org/x/tools=golang.org/x/tools@${held}"; \
    CGO_ENABLED=0 go build -trimpath -o /go/bin/gopls golang.org/x/tools/gopls; \
    cd /; \
    rm -rf /tmp/build-gopls

FROM alpine:3.25 AS base
ARG CODEX_VERSION
ARG GOPLS_VERSION
ARG SERENA_VERSION
ARG UV_VERSION
ARG SERENA_DEPENDENCY_FLOORS

# Install Node.js 20 LTS, Python 3, and runtime dependencies
RUN apk add --no-cache \
    nodejs \
    npm \
    python3 \
    py3-pip \
    ca-certificates \
    tzdata \
    curl \
    git \
    && node --version \
    && npm --version

# Codex CLI, installed globally at its pin.
RUN npm install -g "@openai/codex@${CODEX_VERSION}" \
    && codex --version

# Install Serena MCP server for semantic code navigation via LSP, at its pinned
# tag. uv resolves it with each SERENA_DEPENDENCY_FLOORS requirement overriding
# Serena's own pin of that dependency.
RUN set -eu; \
    if [ -z "${SERENA_VERSION:-}" ] || [ -z "${UV_VERSION:-}" ] || [ -z "${SERENA_DEPENDENCY_FLOORS:-}" ]; then \
        echo "SERENA_VERSION, UV_VERSION and SERENA_DEPENDENCY_FLOORS are required build arguments." >&2; \
        exit 1; \
    fi; \
    pip3 install --break-system-packages "uv==${UV_VERSION}"; \
    printf '%s\n' ${SERENA_DEPENDENCY_FLOORS} > /tmp/serena-overrides.txt; \
    uv pip install --system --break-system-packages --overrides /tmp/serena-overrides.txt \
        "serena-agent @ git+https://github.com/oraios/serena@${SERENA_VERSION}"; \
    rm -f /tmp/serena-overrides.txt; \
    command -v serena

# Copy gopls binary from builder stage
COPY --from=gopls-builder /go/bin/gopls /usr/local/bin/gopls

# Create non-root agent user
RUN addgroup -g 1001 agent \
    && adduser -D -u 1001 -G agent -h /home/agent agent

# Create workspace and config directories with correct ownership
RUN mkdir -p /workspace /home/agent/.codex \
    && chown -R agent:agent /workspace /home/agent

# Copy entrypoint script
COPY --chown=agent:agent entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

# Switch to non-root user
USER agent

WORKDIR /workspace

# Environment variables - secrets injected at runtime, never baked in
ENV OPENAI_API_KEY="" \
    OPENAI_BASE_URL="" \
    QUICBAAS_ADDRESS="" \
    NODE_ENV=production

HEALTHCHECK --interval=30s --timeout=10s --start-period=15s --retries=3 \
    CMD node --version && codex --version || exit 1

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]

LABEL org.opencontainers.image.title="QuicBaaS Codex Agent" \
      org.opencontainers.image.description="OpenAI Codex AI agent container for QuicBaaS integration testing" \
      org.opencontainers.image.vendor="QuicBaaS" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${CODEX_VERSION}" \
      io.quicbaas.agent.codex.version="${CODEX_VERSION}" \
      io.quicbaas.agent.gopls.version="${GOPLS_VERSION}" \
      io.quicbaas.agent.serena.version="${SERENA_VERSION}"
