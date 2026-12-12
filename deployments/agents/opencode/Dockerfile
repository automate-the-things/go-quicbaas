# OpenCode agent container, from the pinned opencode release tarball, its
# SHA-256 checked before it is installed.

# The pins: every version this image installs, never "latest", so the published
# tag names one build. Each default is the pin in pkg/version/toolchain.mk; a
# build with no build arguments (docker-compose.yml) installs them, and the
# buildgate TestAgentImageDockerfilesPinned holds the defaults to the pins.
# OPENCODE_SHA256_X86_64 is the SHA-256 of the pinned release tarball
# (opencode-linux-x64.tar.gz): the build checks the download against it.
ARG OPENCODE_VERSION=v2.4.4
ARG OPENCODE_SHA256_X86_64=c70a43cb2fbbf9724aaba2c7fa47124f5af434f382083fab01508e08ed51c93c
ARG SERENA_VERSION=v2.1.0

FROM alpine:3.25 AS installer
ARG OPENCODE_VERSION
ARG OPENCODE_SHA256_X86_64

# Install dependencies for the download and gopls build. The release tarball
# is the glibc build, so it runs on Alpine through gcompat.
RUN apk add --no-cache \
    go \
    git \
    ca-certificates \
    curl \
    gcompat \
    libstdc++ \
    libgcc \
    && go version

# Install OpenCode at its pin from the release tarball: download it to a file,
# check its SHA-256 against OPENCODE_SHA256_X86_64, then install it, and refuse
# any other version than the pin.
RUN set -eu; \
    if [ -z "${OPENCODE_VERSION:-}" ] || [ -z "${OPENCODE_SHA256_X86_64:-}" ]; then \
        echo "OPENCODE_VERSION and OPENCODE_SHA256_X86_64 are required build arguments." >&2; \
        exit 1; \
    fi; \
    arch="$(uname -m)"; \
    if [ "$arch" != "x86_64" ]; then \
        echo "no pinned opencode digest for $arch (only OPENCODE_SHA256_X86_64 is passed)" >&2; \
        exit 1; \
    fi; \
    tarball="opencode-linux-x64.tar.gz"; \
    curl -fsSL -o "/tmp/$tarball" "https://github.com/anomalyco/opencode/releases/download/${OPENCODE_VERSION}/$tarball"; \
    echo "${OPENCODE_SHA256_X86_64}  /tmp/$tarball" | sha256sum -c -; \
    mkdir -p /tmp/opencode; \
    tar -xzf "/tmp/$tarball" -C /tmp/opencode; \
    install -m 0755 /tmp/opencode/opencode /usr/local/bin/opencode; \
    rm -rf "/tmp/$tarball" /tmp/opencode; \
    installed="$(opencode --version | sed -e 's/^opencode //' -e 's/^v//')"; \
    if [ "${installed}" != "${OPENCODE_VERSION#v}" ]; then \
        echo "opencode --version printed ${installed}, want ${OPENCODE_VERSION#v}" >&2; \
        exit 1; \
    fi

# gopls installed separately if needed at runtime

# Runtime stage - minimal Alpine
FROM alpine:3.25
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
    ripgrep \
    gcompat \
    libstdc++ \
    libgcc

# Install Serena MCP server for semantic code navigation via LSP, at its pinned tag
RUN pip3 install --break-system-packages "git+https://github.com/oraios/serena@${SERENA_VERSION}"

# Copy compiled binaries from installer stage
COPY --from=installer /usr/local/bin/opencode /usr/local/bin/opencode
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
