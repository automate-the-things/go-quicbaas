# OpenCode agent container, from the pinned opencode release tarball, its
# SHA-256 checked before it is installed.

# The pins: every version this image installs, never "latest", so the published
# tag names one build. Each default is the pin in pkg/version/toolchain.mk; a
# build with no build arguments (docker-compose.yml) installs them, and the
# buildgate TestAgentImageDockerfilesPinned holds the defaults to the pins.
# OPENCODE_SHA256_X86_64 and OPENCODE_SHA256_AARCH64 are the SHA-256 of the
# pinned release tarballs (opencode-linux-x64.tar.gz, opencode-linux-arm64.tar.gz):
# the build checks the download for its architecture against its digest.
ARG OPENCODE_VERSION=v2.6.7
ARG OPENCODE_SHA256_X86_64=528ca8f31e1260ac12e3a1898227637fec5254fd0286f0b56dbe740b8ba87217
ARG OPENCODE_SHA256_AARCH64=0dfa90d9c80b232d017b6d14432306e47ed491eb9e99efdf2a8c2b4e261ee184
ARG SERENA_VERSION=v2.1.0
ARG UV_VERSION=0.14.0
ARG SERENA_DEPENDENCY_FLOORS="filelock>=4.2.1"

FROM alpine:3.25 AS installer
ARG OPENCODE_VERSION
ARG OPENCODE_SHA256_X86_64
ARG OPENCODE_SHA256_AARCH64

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

# Install OpenCode at its pin from the release tarball for the build's
# architecture: download it to a file, check its SHA-256 against that
# architecture's digest, then install it, and refuse any other version than the pin.
RUN set -eu; \
    if [ -z "${OPENCODE_VERSION:-}" ] || [ -z "${OPENCODE_SHA256_X86_64:-}" ] || [ -z "${OPENCODE_SHA256_AARCH64:-}" ]; then \
        echo "OPENCODE_VERSION, OPENCODE_SHA256_X86_64 and OPENCODE_SHA256_AARCH64 are required build arguments." >&2; \
        exit 1; \
    fi; \
    arch="$(uname -m)"; \
    case "$arch" in \
        x86_64) platform="linux-x64"; sum="$OPENCODE_SHA256_X86_64" ;; \
        aarch64) platform="linux-arm64"; sum="$OPENCODE_SHA256_AARCH64" ;; \
        *) echo "no pinned opencode release for $arch" >&2; exit 1 ;; \
    esac; \
    tarball="opencode-${platform}.tar.gz"; \
    curl -fsSL -o "/tmp/$tarball" "https://github.com/anomalyco/opencode/releases/download/${OPENCODE_VERSION}/$tarball"; \
    echo "${sum}  /tmp/$tarball" | sha256sum -c -; \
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
ARG UV_VERSION
ARG SERENA_DEPENDENCY_FLOORS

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

# Copy compiled binaries from installer stage
COPY --from=installer /usr/local/bin/opencode /usr/local/bin/opencode
# gopls is optional for LSP support

# The OpenAI-compatible AI SDK package the Ollama provider needs.
# The npm cache, when the build passes it as the devcache_npm_registry secret (go-quicbaas#3162).
RUN --mount=type=secret,id=devcache_npm_registry \
    set -e; \
    if [ -s /run/secrets/devcache_npm_registry ]; then npm_config_registry="$(cat /run/secrets/devcache_npm_registry)"; export npm_config_registry; fi; \
    apk add --no-cache nodejs npm \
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

# Copy the entrypoint and the configuration script it sources
COPY --chown=agent:agent entrypoint.sh /usr/local/bin/entrypoint.sh
COPY --chown=agent:agent configure.sh /usr/local/bin/agent-configure.sh
RUN chmod +x /usr/local/bin/entrypoint.sh /usr/local/bin/agent-configure.sh

# Switch to non-root user
USER agent

WORKDIR /workspace

# Image validation, as the agent user. Serena answers an MCP initialize request
# started the way the entrypoint registers it, on a small module, and opencode
# debug config resolves the configuration the configuration script writes: the
# OpenAI provider's base URL, the Serena server, and QuicBaaS at the https MCP
# URL of a TLS address. The configuration is generated alone, without the
# fleet registration.
RUN set -eu; \
    fixture="$(mktemp -d)"; \
    printf 'module example.com/fixture\n\ngo 1.21\n' > "$fixture/go.mod"; \
    printf 'package fixture\n\nfunc Answer() int { return 42 }\n' > "$fixture/fixture.go"; \
    cd "$fixture"; \
    printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"image-validation","version":"0"}}}' \
        | timeout 120 serena start-mcp-server --transport stdio --project "$fixture" 2>/dev/null \
        | head -c 2000 | grep -q '"name":"Serena"'; \
    OPENAI_API_KEY=image-validation OPENAI_BASE_URL=https://openai.invalid/v1 QUICBAAS_ADDRESS=https://quicbaas.invalid:8443 \
        sh -c '. /usr/local/bin/agent-configure.sh >/dev/null; exec opencode "$@"' sh debug config > "$fixture/config.json"; \
    grep -q '"serena"' "$fixture/config.json"; \
    grep -q 'start-mcp-server' "$fixture/config.json"; \
    grep -q 'https://openai.invalid/v1' "$fixture/config.json"; \
    grep -q 'https://quicbaas.invalid:11443/mcp' "$fixture/config.json"; \
    cd /; \
    rm -rf "$fixture" /workspace/.mcp.json /home/agent/.config/opencode/config.json /home/agent/.serena /home/agent/.cache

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
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${OPENCODE_VERSION}" \
      io.quicbaas.agent.opencode.version="${OPENCODE_VERSION}" \
      io.quicbaas.agent.serena.version="${SERENA_VERSION}"
