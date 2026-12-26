# Codex agent container: Alpine, Node.js, the codex CLI, gopls and Serena; non-root, workspace at /workspace.

# Build gopls binary in an isolated Go stage
FROM golang:1.27.5-alpine AS gopls-builder
RUN go install golang.org/x/tools/gopls@latest

FROM alpine:3.25 AS base

# Install Node.js 20 LTS, Python 3, and runtime dependencies
RUN apk add --no-cache \
    nodejs \
    npm \
    python3 \
    py3-pip \
    ca-certificates \
    tzdata \
    curl \
    && node --version \
    && npm --version

# Codex CLI, installed globally.
# The npm cache, when the build passes it as the devcache_npm_registry secret (go-quicbaas#3162).
RUN --mount=type=secret,id=devcache_npm_registry \
    set -e; \
    if [ -s /run/secrets/devcache_npm_registry ]; then npm_config_registry="$(cat /run/secrets/devcache_npm_registry)"; export npm_config_registry; fi; \
    npm install -g @openai/codex@latest \
    && codex --version

# Install Serena MCP server for semantic code navigation via LSP
RUN pip3 install --break-system-packages serena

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
      org.opencontainers.image.licenses="AGPL-3.0-only"
