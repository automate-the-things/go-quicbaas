# Codex agent container: Alpine, Node.js, the codex CLI, gopls and Serena; non-root, workspace at /workspace.

# Build gopls binary in an isolated Go stage
# The pins: every version this image installs, never "latest", so the published
# tag names one build. Each default is the pin in
# deployments/agents/software-factory-worker/versions.lock (CODEX_VERSION) or
# pkg/version/toolchain.mk (GOPLS_VERSION, SERENA_VERSION); a build with no
# build arguments (docker-compose.yml) installs them, and the buildgate
# TestAgentImageDockerfilesPinned holds the defaults to the pins.
ARG CODEX_VERSION=0.174.0
ARG GOPLS_VERSION=v0.24.0
ARG SERENA_VERSION=v2.1.0

FROM golang:1.27.4-alpine AS gopls-builder
ARG GOPLS_VERSION
RUN go install "golang.org/x/tools/gopls@${GOPLS_VERSION}"

FROM alpine:3.25 AS base
ARG CODEX_VERSION
ARG GOPLS_VERSION
ARG SERENA_VERSION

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

# Install Serena MCP server for semantic code navigation via LSP, at its pinned tag
RUN pip3 install --break-system-packages "git+https://github.com/oraios/serena@${SERENA_VERSION}"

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
