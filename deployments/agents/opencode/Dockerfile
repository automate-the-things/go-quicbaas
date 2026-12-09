# OpenCode agent container, from the official install script.

# The pins: every version this image installs, never "latest", so the published
# tag names one build. Each default is the pin in pkg/version/toolchain.mk; a
# build with no build arguments (docker-compose.yml) installs them, and the
# buildgate TestAgentImageDockerfilesPinned holds the defaults to the pins.
ARG OPENCODE_VERSION=v2.4.4
ARG SERENA_VERSION=v2.1.0

FROM alpine:3.21 AS installer
ARG OPENCODE_VERSION

# Install dependencies for the install script and gopls build
RUN apk add --no-cache \
    go \
    git \
    ca-certificates \
    curl \
    bash \
    && go version

# Install OpenCode at its pin via the official install script, and refuse any
# other version the script might have installed.
RUN curl -fsSL https://opencode.ai/install | bash -s -- --version ${OPENCODE_VERSION#v} \
    && installed="$(/root/.opencode/bin/opencode -v)" \
    && if [ "${installed}" != "${OPENCODE_VERSION#v}" ]; then \
        echo "opencode -v printed ${installed}, want ${OPENCODE_VERSION#v}" >&2; exit 1; \
    fi

# gopls installed separately if needed at runtime

# Runtime stage - minimal Alpine
FROM alpine:3.21
ARG OPENCODE_VERSION
ARG SERENA_VERSION

# Install only runtime dependencies (includes Python 3 for Serena)
RUN apk add --no-cache \
    ca-certificates \
    tzdata \
    curl \
    bash \
    python3 \
    py3-pip \
    git \
    ripgrep

# Install Serena MCP server for semantic code navigation via LSP, at its pinned tag
RUN pip3 install --break-system-packages "git+https://github.com/oraios/serena@${SERENA_VERSION}"

# Copy compiled binaries from installer stage
COPY --from=installer /root/.opencode/bin/opencode /usr/local/bin/opencode
# gopls is optional for LSP support

# The OpenAI-compatible AI SDK package the Ollama provider needs.
RUN apk add --no-cache nodejs npm \
    && mkdir -p /opt/opencode-providers \
    && cd /opt/opencode-providers \
    && npm init -y > /dev/null 2>&1 \
    && npm install @ai-sdk/openai-compatible > /dev/null 2>&1

# Create non-root agent user
RUN addgroup -g 1001 agent \
    && adduser -D -u 1001 -G agent -h /home/agent agent

# Create workspace and config directories with correct ownership
RUN mkdir -p /workspace /home/agent/.config/opencode /home/agent/.opencode \
    && chown -R agent:agent /workspace /home/agent

# Make the AI SDK available globally via NODE_PATH
ENV NODE_PATH=/opt/opencode-providers/node_modules

# Copy entrypoint script
COPY --chown=agent:agent entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

# Switch to non-root user
USER agent

WORKDIR /workspace

# Environment variables - secrets injected at runtime, never baked in
ENV OPENAI_API_KEY="" \
    OPENAI_BASE_URL="" \
    QUICBAAS_ADDRESS=""

HEALTHCHECK --interval=30s --timeout=10s --start-period=15s --retries=3 \
    CMD opencode -v || exit 1

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]

LABEL org.opencontainers.image.title="QuicBaaS OpenCode Agent" \
      org.opencontainers.image.description="OpenCode AI agent with ACP support for QuicBaaS orchestration" \
      org.opencontainers.image.vendor="QuicBaaS" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${OPENCODE_VERSION}" \
      io.quicbaas.agent.opencode.version="${OPENCODE_VERSION}" \
      io.quicbaas.agent.serena.version="${SERENA_VERSION}"
