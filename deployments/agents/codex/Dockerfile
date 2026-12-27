# Codex agent container: Alpine, Node.js, the codex CLI, gopls and Serena; non-root, workspace at /workspace.

# Build gopls binary in an isolated Go stage
# The pins: every version this image installs, never "latest", so the published
# tag names one build. Each default is the pin in
# deployments/agents/software-factory-worker/versions.lock (CODEX_VERSION) or
# pkg/version/toolchain.mk (GOPLS_VERSION, SERENA_VERSION, UV_VERSION and the
# dependency floors); a build with no
# build arguments (docker-compose.yml) installs them, and the buildgate
# TestAgentImageDockerfilesPinned holds the defaults to the pins.
ARG CODEX_VERSION=0.180.0
ARG GOPLS_VERSION=v0.25.0
ARG SERENA_VERSION=v2.1.0
ARG UV_VERSION=0.14.0
ARG GO_TOOL_DEPENDENCY_FLOORS="github.com/klauspost/compress@v1.21.0 golang.org/x/crypto@v0.62.0 golang.org/x/mod@v0.44.0 golang.org/x/net@v0.65.0 golang.org/x/text@v0.45.0 golang.org/x/tools@v0.54.0 google.golang.org/grpc@v1.86.0"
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

# Codex CLI, installed globally at its pin; the build fails unless the
# installed CLI reports that version.
# The npm cache, when the build passes it as the devcache_npm_registry secret (go-quicbaas#3162).
RUN --mount=type=secret,id=devcache_npm_registry \
    set -e; \
    if [ -s /run/secrets/devcache_npm_registry ]; then npm_config_registry="$(cat /run/secrets/devcache_npm_registry)"; export npm_config_registry; fi; \
    npm install -g "@openai/codex@${CODEX_VERSION}" \
    && installed="$(codex --version | sed -n 's/^codex-cli \([0-9][0-9.]*\).*/\1/p')" \
    && if [ "$installed" != "${CODEX_VERSION}" ]; then \
        echo "codex reports version '$installed', not the pin ${CODEX_VERSION}." >&2; \
        exit 1; \
    fi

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

# Copy gopls binary from builder stage, with the Go toolchain it loads
# workspace packages through.
COPY --from=gopls-builder /go/bin/gopls /usr/local/bin/gopls
COPY --from=gopls-builder /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}"

# Create non-root agent user
RUN addgroup -g 1001 agent \
    && adduser -D -u 1001 -G agent -h /home/agent agent

# Create workspace and config directories with correct ownership
RUN mkdir -p /workspace /home/agent/.codex \
    && chown -R agent:agent /workspace /home/agent

# Copy the entrypoint and the configuration script it sources
COPY --chown=agent:agent entrypoint.sh /usr/local/bin/entrypoint.sh
COPY --chown=agent:agent configure.sh /usr/local/bin/agent-configure.sh
RUN chmod +x /usr/local/bin/entrypoint.sh /usr/local/bin/agent-configure.sh

# Switch to non-root user
USER agent

WORKDIR /workspace

# Image validation, as the agent user. gopls loads a small Go module through
# the image's go toolchain and finds its symbol, Serena answers an MCP
# initialize request started the way the entrypoint registers it, on that module,
# and codex lists the Serena and QuicBaaS servers the configuration passes it,
# QuicBaaS at the https MCP URL of a TLS address. The configuration is
# generated alone, without the fleet registration.
RUN set -eu; \
    fixture="$(mktemp -d)"; \
    printf 'module example.com/fixture\n\ngo 1.21\n' > "$fixture/go.mod"; \
    printf 'package fixture\n\nfunc Answer() int { return 42 }\n' > "$fixture/fixture.go"; \
    cd "$fixture"; \
    gopls workspace_symbol Answer | grep -q 'Answer Function'; \
    printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"image-validation","version":"0"}}}' \
        | timeout 120 serena start-mcp-server --transport stdio --project "$fixture" 2>/dev/null \
        | head -c 2000 | grep -q '"name":"Serena"'; \
    QUICBAAS_ADDRESS=https://quicbaas.invalid:8443 \
        sh -c '. /usr/local/bin/agent-configure.sh >/dev/null; exec codex "$@"' sh mcp list --json > "$fixture/servers.json"; \
    grep -q '"serena"' "$fixture/servers.json"; \
    grep -q 'start-mcp-server' "$fixture/servers.json"; \
    grep -q '"quicbaas"' "$fixture/servers.json"; \
    grep -q 'https://quicbaas.invalid:11443/mcp' "$fixture/servers.json"; \
    cd /; \
    rm -rf "$fixture" /workspace/.mcp.json /home/agent/.codex/config.json /home/agent/.serena /home/agent/.cache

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
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${CODEX_VERSION}" \
      io.quicbaas.agent.codex.version="${CODEX_VERSION}" \
      io.quicbaas.agent.gopls.version="${GOPLS_VERSION}" \
      io.quicbaas.agent.serena.version="${SERENA_VERSION}"
