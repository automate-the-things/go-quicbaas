# Software Factory worker
#
# The image a project binding's `worker.image` names. It is where an sdlc
# job's ONE worker session runs: the runner clones the project and its context
# repositories into it, prompts the agent with the issue contract, runs the
# binding's verification commands in it, and commits, signs and pushes from
# it. So the image has to carry every tool those four things need, and nothing
# that could stand in for a credential.
#
# WHAT IS HERE AND WHY:
#
#   claude-code    the agent the ACP backend drives, as deployments/agents/
#                  claude-code installs it.
#   opencode       the ACP agent a fleet node drives against a local model
#                  server (the review model on ollama); pinned release binary.
#   gh             the GitHub CLI; pinned release binary, digest checked.
#   git            the runner's checkout and publish steps are git commands
#                  exec'd into this container (pkg/sdlc/checkout.go,
#                  pkg/sdlc/publish.go).
#   ssh-keygen     git signs commits with `gpg.format=ssh`, which invokes
#                  ssh-keygen to talk to the agent on $SSH_AUTH_SOCK. Without
#                  it every signed commit fails.
#   openssh-client the `ssh` binary itself. git has NO built-in ssh transport:
#                  it execs `ssh`, so an image without one turns every
#                  `git clone ssh://...` into "sh: ssh: not found" and exit
#                  128. ssh-keygen is a separate package and does not bring
#                  it, which is exactly how the first containerized worker
#                  runs failed.
#   go + make      the binding's verification commands are the project's own
#                  (`make build`, `make test`, `make lint`), and a Go project's
#                  are what this factory builds.
#   build-essential `go test -race` and any cgo dependency need a C toolchain;
#                  a project whose tests do not build cannot be verified.
#   libssl-dev     OpenSSL headers: go-tpm-tools' TPM simulator (go-xkms
#                  pkg/tpm2) includes <openssl/aes.h>, so without them `make
#                  lint` fails typechecking with "openssl/aes.h: No such file"
#                  (go-quicbaas#1164).
#   libusb-1.0-0-dev  libusb headers and pkg-config file: go-xkms `xkey` is
#                  cgo over libusb, and fails to typecheck without them.
#   sudo           the agent has passwordless sudo inside this container, so it
#                  can install a toolchain the image does not carry and run
#                  anything a task needs. The container is the isolation
#                  boundary; rationing privilege inside it only costs attempts
#                  (go-quicbaas#927). See the sudoers block below for why this
#                  is sudo rather than `USER root`.
#   golangci-lint  `make lint` IS a verification command on every Go project in
#   gosec          this fleet, and `make check` (fmt vet lint gosec vuln) and
#   govulncheck    `make security` name the two scanners. An image without them
#                  cannot verify anything: the target exits non-zero with
#                  "golangci-lint is required but not installed" on a tree that
#                  is perfectly clean, so every review round fails and every Go
#                  project escalates to a human (go-quicbaas#772). They are
#                  installed at the versions the repository pins, PASSED IN as
#                  build arguments by `make build-worker-image` from the
#                  Makefile's own GOLANGCI_VERSION / GOSEC_VERSION /
#                  GOVULNCHECK_VERSION, so the image cannot drift from the
#                  verdict CI reaches with the same pins.
#   actionlint     the fleet's `make lint` lints GitHub Actions workflows
#   shellcheck     (devops.md: `make lint` = gofmt, vet, golangci-lint,
#                  actionlint), and actionlint delegates every SC* rule to
#                  shellcheck. With shellcheck absent actionlint SILENTLY skips
#                  those rules and still exits 0, so a project's target fails
#                  closed without it — and without either tool `make lint`
#                  failed verification in this image on a tree CI passed
#                  (go-quicbaas#1039, go-blockstore). Pinned the same way, from
#                  the Makefile's ACTIONLINT_VERSION / SHELLCHECK_VERSION.
#
#                  TRIVY IS DELIBERATELY ABSENT. It is the fourth member of
#                  `make security`, but it is an image/filesystem scanner whose
#                  every run downloads a vulnerability database — in a worker
#                  sandbox whose network policy is the operator's to decide it
#                  would fail for the environment rather than for the diff. A
#                  binding that needs it must name an image that carries it.
#   serena         the semantic code-retrieval MCP server, and the language
#   language       servers it drives -- Go, Python, TypeScript/JavaScript,
#   servers        Rust, C/C++, Ruby, bash, markdown and YAML -- BAKED IN, so a
#                  session with an empty HOME and no network still reads code
#                  by symbol (see the serena block below).
#
# THE BASE IS debian:trixie-slim: the smallest standard glibc image with a
# shell. bookworm-slim is 2 MB smaller compressed but oldstable; ubuntu:24.04
# is the same size with a shorter-lived stable line; distroless has no shell,
# and every tool here runs through one. It was Alpine until the image carried
# language servers: they, opencode, protoc and clangd are all published as
# glibc builds, and on musl each needed gcompat or a patch to serena's own
# platform detection.
#
# THERE IS NO ENTRYPOINT THAT MATTERS. Every sandboxed spawn path clears the
# image's entrypoint and runs the agent binary as the container's command
# (pkg/orchestration: sandboxSpec, called by spawnContainerCLI for a CLI-mode
# backend and spawnContainerJSONRPC for an ACP one), so an entrypoint that
# cloned would never run. The clone is driven by the runner instead.
#
# WHAT THE COMMAND IS, THOUGH, MATTERS. The CLI path runs `claude` — by name,
# resolved on PATH — followed by the stream-json flags the daemon configured
# (`--print --input-format stream-json --output-format stream-json --verbose`).
# The `CMD ["claude"]` below therefore documents the image's purpose rather than
# driving it; what the image must actually guarantee is that `claude` is on the
# PATH of the uid the spawn runs as.
#
# NO SECRET IS BAKED. No API key, no forge token, no signing key, and no
# environment variable declared to hold one. The forge token arrives as a
# read-only file under /run/quicbaas/workspace and the signing key never
# arrives at all — what arrives is a socket to an agent that holds it.

# The Go toolchain the projects this factory builds pin in their go.mod. It is
# passed by `make build-worker-image` from the Makefile's own GO_VERSION, so
# the image and the repository never disagree about it. No default, for the
# reason the verification pins below give.
ARG GO_VERSION

# The verification toolchain's pins. THEY HAVE NO DEFAULT ON PURPOSE.
#
# `make build-worker-image` passes the Makefile's GOLANGCI_VERSION,
# GOSEC_VERSION and GOVULNCHECK_VERSION, which are the same values CI installs
# (.github/workflows/ci.yml reads them from the Makefile through `make
# print-<VAR>`) and the same values `make install-tools` puts on a developer's
# machine. A default here would be a fourth copy of a pin, and a copy of a pin
# is a pin that drifts — the whole defect this build argument exists to close
# (go-quicbaas#772). Building this file without them fails, by design, with the
# command to use instead.
#
# golangci-lint in particular is pinned for a documented reason — v2.13.x
# panics under Go 1.26 — so an image that floated to @latest would fail a branch
# for a reason that has nothing to do with the branch. Unpin tracker: go-qrdb#42.
ARG GOLANGCI_VERSION
ARG GOSEC_VERSION
ARG GOVULNCHECK_VERSION
ARG ACTIONLINT_VERSION

# protoc-gen-go and protoc-gen-go-grpc are the Go code-generator plugins protoc
# invokes to turn a .proto file into Go and gRPC code. Each is its own module,
# `go install`ed below exactly like the three tools above, at the tag a Go
# project's generated code is checked in against.
ARG PROTOC_GEN_GO_VERSION
ARG PROTOC_GEN_GO_GRPC_VERSION

FROM golang:${GO_VERSION}-trixie AS toolchain

# `go install`, the way the CI runner installs the same three tools, so the
# worker and CI reach their verdicts with binaries built from the same source
# at the same tag by the same toolchain. CGO_ENABLED=0 keeps them static, so
# they run in the runtime stage unchanged.
ARG GOLANGCI_VERSION
ARG GOSEC_VERSION
ARG GOVULNCHECK_VERSION
ARG ACTIONLINT_VERSION
ARG PROTOC_GEN_GO_VERSION
ARG PROTOC_GEN_GO_GRPC_VERSION

# gopls is not a verdict tool — it is SERENA'S GO LANGUAGE SERVER, and serena is
# how an agent reads this codebase without burning its context on whole files.
# It is built here for the same reason as the three above: static, from source,
# by this toolchain, at the pin CI's own gopls would be.
ARG GOPLS_VERSION

# gitleaks, the credential scanner the ai-native diff guard runs (installed in
# the runtime stage below). Its release binaries are linked with a Go and
# dependencies that carry fixed CVEs, so it is built here from its module at
# this pin, the version CI runs, like gosec and gopls.
ARG GITLEAKS_VERSION

# The dependency floors gopls, gosec and gitleaks are built with (toolchain.mk's
# GO_TOOL_DEPENDENCY_FLOORS, which says which CVEs they close). Space-separated
# module@version pairs; no default, for the same reason as the pins above.
ARG GO_TOOL_DEPENDENCY_FLOORS

# DEVCACHE_GOPROXY is the fleet's Go module cache
# (../handbook/software/conventions/devops.md section 2a). NO DEFAULT, and
# NEVER a build arg or an ENV: a build arg is recorded with its value in the
# image history, and unset (the common case away from the fleet) must build
# exactly as it did before the cache existed. It arrives as the BuildKit
# secret devcache_goproxy, passed only when set, and is turned into GOPROXY
# for the one RUN below that runs `go install` / `go get` / `go build`, and
# nowhere else.
ENV CGO_ENABLED=0 GOBIN=/toolchain/bin

RUN --mount=type=secret,id=devcache_goproxy \
    set -eux; \
    if [ -z "${GOLANGCI_VERSION:-}" ] || [ -z "${GOSEC_VERSION:-}" ] || [ -z "${GOVULNCHECK_VERSION:-}" ] || [ -z "${ACTIONLINT_VERSION:-}" ] || [ -z "${GOPLS_VERSION:-}" ] || [ -z "${GITLEAKS_VERSION:-}" ] || [ -z "${GO_TOOL_DEPENDENCY_FLOORS:-}" ] || [ -z "${PROTOC_GEN_GO_VERSION:-}" ] || [ -z "${PROTOC_GEN_GO_GRPC_VERSION:-}" ]; then \
        echo "GOLANGCI_VERSION, GOSEC_VERSION, GOVULNCHECK_VERSION, ACTIONLINT_VERSION, GOPLS_VERSION, GITLEAKS_VERSION, GO_TOOL_DEPENDENCY_FLOORS, PROTOC_GEN_GO_VERSION and PROTOC_GEN_GO_GRPC_VERSION are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the Makefile's pins." >&2; \
        exit 1; \
    fi; \
    { set +x; } 2>/dev/null; \
    DEVCACHE_GOPROXY="$(cat /run/secrets/devcache_goproxy 2>/dev/null || :)"; \
    GOPROXY="${DEVCACHE_GOPROXY:+${DEVCACHE_GOPROXY%/}|https://proxy.golang.org|direct}"; \
    [ -z "${GOPROXY}" ] || export GOPROXY; \
    unset DEVCACHE_GOPROXY; \
    set -x; \
    go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GOLANGCI_VERSION}"; \
    go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}"; \
    go install "github.com/rhysd/actionlint/cmd/actionlint@${ACTIONLINT_VERSION}"; \
    go install "google.golang.org/protobuf/cmd/protoc-gen-go@${PROTOC_GEN_GO_VERSION}"; \
    go install "google.golang.org/grpc/cmd/protoc-gen-go-grpc@${PROTOC_GEN_GO_GRPC_VERSION}"; \
    # gopls, gosec and gitleaks are the tools this image ships whose own newest
    # releases carry vulnerable dependencies, and `go install tool@version`
    # cannot change a dependency. So each is built from a throwaway module:
    # require the tool at its pin, raise every floor the tool already depends
    # on (a floor it does not use would only drag unrelated modules along),
    # and `go build` the tool's main package. Every module is resolved through
    # the proxy and verified against the checksum database into that module's
    # go.sum, and every version is fixed, so the build is reproducible.
    # The floors go to ONE `go get`, not one each: applied one at a time, a
    # later floor below what an earlier one requires (x/text v0.42.0 after
    # x/net v0.62.0, which requires x/text v0.43.0) silently downgrades the
    # earlier one; resolved together, an inconsistent list fails the build.
    # The tool is then resolved again at its pin: a raised module can import a
    # module that go.sum does not have yet, and `go build` never adds one.
    #
    #   $1  binary name        $2  main package        $3  its pin
    #   $4  -ldflags           $5  a module the tool is released in lockstep
    #                              with, held at the version the tool requires
    build_with_floors() { \
        dir="/tmp/build-$1"; \
        mkdir -p "$dir"; \
        cd "$dir"; \
        go mod init "build.local/$1"; \
        go get "$2@$3"; \
        if [ -n "$5" ]; then held="$(go list -m -f '{{.Version}}' "$5")"; fi; \
        floors=""; \
        for floor in ${GO_TOOL_DEPENDENCY_FLOORS}; do \
            if go list -m "${floor%@*}" >/dev/null 2>&1; then floors="$floors $floor"; fi; \
        done; \
        if [ -n "$floors" ]; then go get $floors; fi; \
        go get "$2@$3"; \
        if [ -n "$5" ]; then go mod edit -replace "$5=$5@$held"; fi; \
        go build -trimpath -ldflags "$4" -o "${GOBIN}/$1" "$2"; \
        cd /; \
        rm -rf "$dir"; \
    }; \
    # gosec stamps its version only through main.Version; a bare build
    # reports "Version: dev", which makes every scan unreproducible (the
    # fleet learned this on go-luks2#21) and is what the ci-runner image
    # avoids the same way.
    build_with_floors gosec "github.com/securego/gosec/v2/cmd/gosec" "${GOSEC_VERSION}" "-X main.Version=${GOSEC_VERSION}" ""; \
    # gopls compiles only against the exact golang.org/x/tools commit it was
    # released with (it imports x/tools' internal packages), and every fixed
    # golang.org/x/mod requires a newer x/tools -- for x/mod's own tests, not
    # its code. So x/tools is held at gopls's version while x/mod is raised.
    build_with_floors gopls "golang.org/x/tools/gopls" "${GOPLS_VERSION}" "" "golang.org/x/tools"; \
    # gitleaks stamps its version as its release build does (goreleaser's
    # -X version.Version, without the v); a bare build reports "version is
    # set by build process". It is moved out of GOBIN, which the runtime
    # stage copies to GOPATH/bin, because the runtime stage installs it in
    # /usr/local/bin, where the diff guard and the toolchain probe run it.
    build_with_floors gitleaks "github.com/zricethezav/gitleaks/v8" "${GITLEAKS_VERSION}" "-X github.com/zricethezav/gitleaks/v8/version.Version=${GITLEAKS_VERSION#v}" ""; \
    mkdir -p /toolchain/gitleaks; \
    mv "${GOBIN}/gitleaks" /toolchain/gitleaks/gitleaks; \
    "${GOBIN}/gopls" version; \
    "${GOBIN}/gosec" -version; \
    /toolchain/gitleaks/gitleaks version

FROM debian:trixie-slim

# `apt-get upgrade` FIRST: fixed packages already in Debian's archive reach this
# image without waiting for a new debian:trixie-slim tag to pick them up -- the
# trivy gate `make push-worker-image` runs reads the installed versions, not the
# base tag (go-quicbaas#1161). --no-install-recommends keeps what is installed
# to what is named here; the package lists are removed in the same layer, so
# anything that installs later (sudo's proof below, a worker's own install)
# runs `apt-get update` first.
#
# What the names below are for, beyond the header: xz-utils and unzip unpack
# the release tarballs and zips below; python3 runs serena (uv installs it);
# ruby, ruby-dev and ruby-bundler are what ruby-lsp installs against and
# re-execs through; libicu76 is the ICU marksman's .NET runtime loads (it is
# not built invariant-globalization), named rather than left to arrive with
# WebKit; jq is what release scripts run in a worker need, starting with
# go-enclave's release.sh (go-quicbaas#1431); the headless JDK, at the
# OPENJDK_MAJOR pin (toolchain.mk), is the Java a Java project builds with
# (go-quicbaas#1746). gcovr is the coverage report trusted-firmware's
# `make test` runs (go-quicbaas#1829).
# file, cpio and wget are what go-trusted-platform's netboot and iso tests run (go-quicbaas#3117).
#
# git refuses a remote URL that carries a credential (go-quicbaas#3467):
# transfer.credentialsInUrl=die at system scope, so a clone, fetch or push of
# `https://user:token@host/...` fails before any network call instead of
# storing the token in .git/config or showing it in output and process
# listings. Credential helpers and header-based authentication
# (http.extraHeader) are untouched. A git that drops the system config
# (GIT_CONFIG_NOSYSTEM, as the merge-result base lookup in pkg/sdlc does) does
# not see this setting, so that lookup refuses a credentialed URL itself
# before any git runs (go-quicbaas#3605).
#
# DEVCACHE_APT_PROXY: the fleet's apt cache (go-quicbaas#3162), like the Go
# and npm caches below a BuildKit secret (devcache_apt_proxy), never a build
# arg or an ENV. Each apt RUN writes it into apt.conf.d when it is set and
# removes the file before the layer ends; unset, apt uses the public mirrors.
ARG OPENJDK_MAJOR
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eux; \
    if [ -z "${OPENJDK_MAJOR}" ]; then \
        echo "OPENJDK_MAJOR is a required build argument. Build with 'make build-worker-image', which passes the repository's pins." >&2; \
        exit 1; \
    fi; \
    export DEBIAN_FRONTEND=noninteractive; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    apt-get update; \
    apt-get upgrade -y; \
    apt-get install -y --no-install-recommends \
        git \
        openssh-client \
        make \
        build-essential \
        libssl-dev \
        libusb-1.0-0-dev \
        bash \
        grep \
        rsync \
        pkgconf \
        libgtk-3-dev \
        libwebkit2gtk-4.1-dev \
        cryptsetup-bin \
        curl \
        ca-certificates \
        tzdata \
        sudo \
        xz-utils \
        unzip \
        python3 \
        python3-pip \
        python3-yaml \
        ruby \
        ruby-dev \
        ruby-bundler \
        libicu76 \
        "openjdk-${OPENJDK_MAJOR}-jdk-headless" \
        gcovr \
        file \
        cpio \
        wget \
        jq; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/apt/apt.conf.d/99devcache-proxy; \
    git config --system transfer.credentialsInUrl die; \
    java -version 2>&1 | head -1 | grep -qF "\"${OPENJDK_MAJOR}."; \
    python3 -c 'import yaml'

# DEVCACHE-ENV, the dev caches' client (../handbook/software/conventions/
# devops.md section 2a). Embedded byte-for-byte via a BuildKit heredoc so it
# lands in the image with NO build context -- this Dockerfile is built with
# `docker build --file -` and an EMPTY context directory (see
# pkg/orchestration/container_image.go buildImageArgs), which rules out a
# plain COPY from a build directory. Unconfigured -- no DEVCACHE_* build arg
# set, or a cache that does not answer -- it changes nothing: every tool it
# feeds keeps its default behaviour.
#
# PROVENANCE: dev-cache v0.1.0, client/devcache-env, SHA-256
# 54ebcd1955daa328f31ebe8c93b50b71fcb9489a4a45a0a2986c530d4517cd29. The RUN
# below checks the copy that landed in this layer against that exact digest,
# so a byte this was not vendored from fails the build rather than the image.
COPY --chmod=0755 <<'DEVCACHE_ENV_SCRIPT' /usr/local/bin/devcache-env
#!/bin/sh
# devcache-env: turn the DEVCACHE_* variables into tool settings.
#
#   devcache-env [FORMAT]      FORMAT: sh (default) | env | apt-conf | apt-detect | daemon-json | report
#   devcache-apt-proxy URI     (a symlink to this script) apt's Proxy-Auto-Detect hook
#
# Each cache has its own variable. A variable that is unset or empty, or
# whose server does not answer, produces NO setting for its tool, so the tool
# keeps its default behaviour (no proxy). Nothing is ever forced.
#
#   DEVCACHE_GOPROXY          Go module proxy URL          -> GOPROXY="<url>|https://proxy.golang.org|direct"
#   DEVCACHE_GOPRIVATE        private module patterns      -> GOPRIVATE, GONOPROXY, GONOSUMDB (always, merged
#                                                             with any already set; never sent to a proxy)
#   DEVCACHE_NPM_REGISTRY     npm registry cache URL       -> npm_config_registry
#   DEVCACHE_APT_PROXY        apt cache URL                -> apt-conf / apt-detect output
#   DEVCACHE_DOCKER_MIRROR    Docker Hub pull-through URL  -> DEVCACHE_DOCKERHUB_REGISTRY, daemon-json registry-mirrors
#   DEVCACHE_MCR_MIRROR       mcr.microsoft.com cache URL  -> DEVCACHE_MCR_REGISTRY
#   DEVCACHE_GHCR_MIRROR      ghcr.io cache URL            -> DEVCACHE_GHCR_REGISTRY, TRIVY_DB_REPOSITORY,
#                                                             TRIVY_JAVA_DB_REPOSITORY (+ TRIVY_INSECURE for http)
#   DEVCACHE_PLAYWRIGHT_HOST  Playwright browser cache URL -> PLAYWRIGHT_DOWNLOAD_HOST
#
#   DEVCACHE_PROBE_TIMEOUT    seconds per reachability probe (default 2)
#   DEVCACHE_CONFIG           file of DEVCACHE_*=value lines (default /etc/devcache/client.env). A
#                             variable present in the environment, even empty, wins over the file.
#
# Formats:
#   sh           `export K='v'` lines:   eval "$(devcache-env)"
#   env          `K=v` lines, for docker --env-file and $GITHUB_ENV:  devcache-env env >> "$GITHUB_ENV"
#   apt-conf     an apt.conf line with the proxy, or nothing:  devcache-env apt-conf > /etc/apt/apt.conf.d/01devcache
#   apt-detect   the apt proxy URL, or DIRECT (what apt's Proxy-Auto-Detect expects)
#   daemon-json  a dockerd daemon.json fragment (registry-mirrors, insecure-registries); not probed,
#                because dockerd falls back to the upstream itself when a mirror fails
#   report       one line per cache: configured value and whether it answers
set -u

VARS="DEVCACHE_GOPROXY DEVCACHE_GOPRIVATE DEVCACHE_NPM_REGISTRY DEVCACHE_APT_PROXY DEVCACHE_DOCKER_MIRROR DEVCACHE_MCR_MIRROR DEVCACHE_GHCR_MIRROR DEVCACHE_PLAYWRIGHT_HOST DEVCACHE_PROBE_TIMEOUT"

die() { echo "devcache-env: $*" >&2; exit 2; }

# load_config: fill DEVCACHE_* variables that are absent from the
# environment from DEVCACHE_CONFIG. Only KEY=value lines for known keys are
# read; the file is never sourced.
load_config() {
	f="${DEVCACHE_CONFIG:-/etc/devcache/client.env}"
	[ -r "$f" ] || return 0
	for v in $VARS; do
		eval "isset=\${$v+x}"
		[ -z "$isset" ] || continue
		line="$(grep -E "^[[:space:]]*(export[[:space:]]+)?$v=" "$f" | tail -n 1)" || continue
		[ -n "$line" ] || continue
		val="${line#*=}"
		val="$(printf '%s' "$val" | sed -e 's/[[:space:]]*$//' -e "s/^'\(.*\)'\$/\1/" -e 's/^"\(.*\)"$/\1/')"
		case "$val" in *[\'\"\`\$\\]*) die "$f: $v: quotes, backticks, \$ and \\ are not allowed in values" ;; esac
		eval "$v=\$val"
	done
}

# url_hostport URL: host:port of an http(s) URL, with the scheme's default port.
url_hostport() {
	rest="${1#*://}"
	rest="${rest%%/*}"
	case "$rest" in
	*\]:*) printf '%s\n' "$rest" ;;                       # [v6]:port
	\[*\]) printf '%s:%s\n' "$rest" "$(default_port "$1")" ;; # [v6]
	*:*) printf '%s\n' "$rest" ;;
	*) printf '%s:%s\n' "$rest" "$(default_port "$1")" ;;
	esac
}
default_port() { case "$1" in https://*) echo 443 ;; *) echo 80 ;; esac; }

# registry_host URL: what an image reference uses: host[:port], no scheme.
registry_host() { r="${1#*://}"; printf '%s\n' "${r%%/*}"; }

valid_url() { case "$1" in http://?* | https://?*) return 0 ;; *) return 1 ;; esac; }

# reachable URL: any HTTP answer within the timeout. curl, then wget, then a
# bare TCP connect through bash; with none of them, unreachable (no proxy).
reachable() {
	t="${DEVCACHE_PROBE_TIMEOUT:-2}"
	if command -v curl >/dev/null 2>&1; then
		curl -s -o /dev/null --connect-timeout "$t" --max-time "$((t + 1))" "$1" 2>/dev/null
		return $?
	fi
	if command -v wget >/dev/null 2>&1; then
		wget -S --spider -q -T "$t" -t 1 "$1" 2>&1 | grep -q 'HTTP/'
		return $?
	fi
	if command -v bash >/dev/null 2>&1 && command -v timeout >/dev/null 2>&1; then
		hp="$(url_hostport "$1")"
		h="${hp%:*}"; p="${hp##*:}"; h="${h#[}"; h="${h%]}"
		# shellcheck disable=SC2016 # expanded by the inner bash, from its arguments
		timeout "$t" bash -c ': < "/dev/tcp/$0/$1"' "$h" "$p" 2>/dev/null
		return $?
	fi
	return 1
}

# use VAR: succeed when VAR is a set, valid, reachable URL.
use() {
	eval "u=\${$1:-}"
	[ -n "$u" ] || return 1
	valid_url "$u" || { echo "devcache-env: $1=$u is not an http(s) URL; ignored" >&2; return 1; }
	reachable "$u"
}

# merge_patterns A B: comma-separated union, order kept, duplicates dropped.
merge_patterns() {
	printf '%s,%s\n' "$1" "$2" | tr ',' '\n' | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' |
		awk 'length($0) && !seen[$0]++' | paste -sd, -
}

OUT=""
add() { OUT="$OUT$1=$2
"; }

# settings: the KEY=value lines every env-style format prints.
settings() {
	for v in $VARS; do
		eval "val=\${$v:-}"
		[ -z "$val" ] || add "$v" "$val"
	done
	priv="$(merge_patterns "${GOPRIVATE:-}" "${DEVCACHE_GOPRIVATE:-}")"
	if [ -n "$priv" ]; then
		# GOPRIVATE implies GONOPROXY and GONOSUMDB only while those are
		# unset, so all three are set: private module paths never reach a
		# proxy or the checksum database, even on a cache miss.
		add GOPRIVATE "$priv"
		add GONOPROXY "$(merge_patterns "${GONOPROXY:-}" "$priv")"
		add GONOSUMDB "$(merge_patterns "${GONOSUMDB:-}" "$priv")"
	fi
	if use DEVCACHE_GOPROXY; then
		add GOPROXY "${DEVCACHE_GOPROXY%/}|https://proxy.golang.org|direct"
	fi
	if use DEVCACHE_NPM_REGISTRY; then
		add npm_config_registry "${DEVCACHE_NPM_REGISTRY%/}/"
	fi
	if use DEVCACHE_PLAYWRIGHT_HOST; then
		add PLAYWRIGHT_DOWNLOAD_HOST "${DEVCACHE_PLAYWRIGHT_HOST%/}"
	fi
	hub=docker.io mcr=mcr.microsoft.com ghcr=ghcr.io
	if use DEVCACHE_DOCKER_MIRROR; then hub="$(registry_host "$DEVCACHE_DOCKER_MIRROR")"; fi
	if use DEVCACHE_MCR_MIRROR; then mcr="$(registry_host "$DEVCACHE_MCR_MIRROR")"; fi
	add DEVCACHE_DOCKERHUB_REGISTRY "$hub"
	add DEVCACHE_MCR_REGISTRY "$mcr"
	if use DEVCACHE_GHCR_MIRROR; then
		ghcr="$(registry_host "$DEVCACHE_GHCR_MIRROR")"
		add TRIVY_DB_REPOSITORY "$ghcr/aquasecurity/trivy-db:2"
		add TRIVY_JAVA_DB_REPOSITORY "$ghcr/aquasecurity/trivy-java-db:1"
		case "$DEVCACHE_GHCR_MIRROR" in http://*) add TRIVY_INSECURE true ;; esac
	fi
	add DEVCACHE_GHCR_REGISTRY "$ghcr"
}

# apt_proxy: the apt proxy URL when usable, else nothing.
apt_proxy() { if use DEVCACHE_APT_PROXY; then printf '%s\n' "${DEVCACHE_APT_PROXY%/}"; fi; }

json_list() {
	first=1
	printf '['
	for x in "$@"; do
		[ "$first" = 1 ] || printf ', '
		first=0
		printf '"%s"' "$x"
	done
	printf ']'
}

daemon_json() {
	mirrors="" insecure=""
	for v in DEVCACHE_DOCKER_MIRROR DEVCACHE_MCR_MIRROR DEVCACHE_GHCR_MIRROR; do
		eval "u=\${$v:-}"
		[ -n "$u" ] || continue
		valid_url "$u" || { echo "devcache-env: $v=$u is not an http(s) URL; ignored" >&2; continue; }
		[ "$v" != DEVCACHE_DOCKER_MIRROR ] || mirrors="${u%/}"
		case "$u" in http://*) insecure="$insecure $(registry_host "$u")" ;; esac
	done
	# shellcheck disable=SC2086
	printf '{"registry-mirrors": %s, "insecure-registries": %s}\n' \
		"$(if [ -n "$mirrors" ]; then json_list "$mirrors"; else printf '[]'; fi)" \
		"$(set -f; json_list $insecure)"
}

report() {
	for v in DEVCACHE_GOPROXY DEVCACHE_NPM_REGISTRY DEVCACHE_APT_PROXY DEVCACHE_DOCKER_MIRROR DEVCACHE_MCR_MIRROR DEVCACHE_GHCR_MIRROR DEVCACHE_PLAYWRIGHT_HOST; do
		eval "u=\${$v:-}"
		if [ -z "$u" ]; then s="unset (no proxy)"
		elif ! valid_url "$u"; then s="INVALID (no proxy)"
		elif reachable "$u"; then s="up"
		else s="UNREACHABLE (no proxy)"; fi
		printf '%-26s %-40s %s\n' "$v" "${u:--}" "$s"
	done
	printf '%-26s %s\n' DEVCACHE_GOPRIVATE "${DEVCACHE_GOPRIVATE:--}"
}

load_config
fmt="${1:-sh}"
case "${0##*/}" in devcache-apt-proxy) fmt=apt-detect ;; esac

case "$fmt" in
sh)
	settings
	printf '%s' "$OUT" | while IFS= read -r line; do
		[ -n "$line" ] || continue
		k="${line%%=*}" val="${line#*=}"
		printf "export %s='%s'\n" "$k" "$(printf '%s' "$val" | sed "s/'/'\\\\''/g")"
	done
	;;
env) settings; printf '%s' "$OUT" ;;
apt-conf)
	p="$(apt_proxy)"
	if [ -n "$p" ]; then printf 'Acquire::http::Proxy "%s";\n' "$p"; fi
	;;
apt-detect) p="$(apt_proxy)"; printf '%s\n' "${p:-DIRECT}" ;;
daemon-json) daemon_json ;;
report) report ;;
-h | --help | help) sed -n '2,36p' "$0" | sed 's/^# \{0,1\}//' ;;
*) die "unknown format '$fmt' (sh, env, apt-conf, apt-detect, daemon-json, report)" ;;
esac
DEVCACHE_ENV_SCRIPT
RUN echo "54ebcd1955daa328f31ebe8c93b50b71fcb9489a4a45a0a2986c530d4517cd29  /usr/local/bin/devcache-env" | sha256sum -c -

# pkgconf, libgtk-3-dev and libwebkit2gtk-4.1-dev are what `make build` needs to
# link the client's embedded desktop GUI (CGO + Wails/GTK/WebKit): the same
# packages CI's Build job installs before `make build`, and provisioned here
# for the same reason CI gives — rather than narrowing what the Build gate
# covers. Without them build-cli dies on its pkg-config guard, and a worker
# either fails verification (go-quicbaas #53, 2026-09-21) or installs them
# by hand in every round.
#
# cryptsetup is a TEST dependency of a factory project, not of this repo.
# go-luks2's unit tier runs LUKS2 conformance tests against the reference
# implementation and fails them on purpose when the binary is absent (they
# read and write image files; no loop device, no root). Without it every
# go-luks2 delivery failed `make test` on six TestConformance_* cases however
# correct the change was (go-quicbaas #1003, go-luks2 #12 and #114). Debian
# ships the binary in cryptsetup-bin, at /usr/sbin/cryptsetup -- a directory a
# non-root login shell's PATH lacks until the profile.d file below adds it.
#
# SHELLCHECK, actionlint's SC* backend (see the header). It is a Haskell
# program, so unlike the Go tools it cannot be `go install`ed; the upstream
# release binary is statically linked. The version
# and the SHA-256 of each architecture's tarball are the Makefile's
# (SHELLCHECK_VERSION, SHELLCHECK_SHA256_*), passed in by `make
# build-worker-image` with no default here for the same reason as the Go pins:
# a default is a second copy that drifts. The digest is checked because the
# project publishes no checksum file to check it against. It lands in
# /usr/local/bin, which survives the login shell's PATH reset below.
ARG SHELLCHECK_VERSION
ARG SHELLCHECK_SHA256_X86_64
ARG SHELLCHECK_SHA256_AARCH64
RUN set -eux; \
    if [ -z "${SHELLCHECK_VERSION:-}" ] || [ -z "${SHELLCHECK_SHA256_X86_64:-}" ] || [ -z "${SHELLCHECK_SHA256_AARCH64:-}" ]; then \
        echo "SHELLCHECK_VERSION, SHELLCHECK_SHA256_X86_64 and SHELLCHECK_SHA256_AARCH64 are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the Makefile's pins." >&2; \
        exit 1; \
    fi; \
    arch="$(uname -m)"; \
    case "$arch" in \
        x86_64) sum="$SHELLCHECK_SHA256_X86_64" ;; \
        aarch64) sum="$SHELLCHECK_SHA256_AARCH64" ;; \
        *) echo "no pinned shellcheck release for $arch" >&2; exit 1 ;; \
    esac; \
    tarball="shellcheck-${SHELLCHECK_VERSION}.linux.${arch}.tar.xz"; \
    curl -fsSL -o "/tmp/$tarball" "https://github.com/koalaman/shellcheck/releases/download/${SHELLCHECK_VERSION}/$tarball"; \
    echo "$sum  /tmp/$tarball" | sha256sum -c -; \
    tar -xJf "/tmp/$tarball" -C /tmp; \
    install -m 0755 "/tmp/shellcheck-${SHELLCHECK_VERSION}/shellcheck" /usr/local/bin/shellcheck; \
    rm -rf "/tmp/$tarball" "/tmp/shellcheck-${SHELLCHECK_VERSION}"; \
    shellcheck --version

# PROTOC, the protobuf compiler a Go project with .proto files regenerates
# code with inside this image, instead of host-mounting protoc (which breaks
# the container-only tooling rule). `protoc --version` prints `libprotoc
# <PROTOC_VERSION>`, the version a generated .pb.go names in its `// protoc`
# header -- so moving the pin means a project with committed .pb.go files
# regenerates them (pkg/version/toolchain.mk).
#
# FROM THE RELEASE ZIP. Upstream publishes no checksum file for the release
# asset, so the SHA-256 of each architecture's zip is pinned beside the
# version, like shellcheck's -- passed in by `make build-worker-image` with no
# default here, for the same reason as every other pin: a default is a second
# copy that drifts.
#
# include/google/protobuf/*.proto (the well-known types) lands at
# /usr/local/include, which protoc searches by default relative to its own
# bin directory (<bin>/../include) -- no -I needed for them.
ARG PROTOC_VERSION
ARG PROTOC_SHA256_X86_64
ARG PROTOC_SHA256_AARCH64
RUN set -eux; \
    if [ -z "${PROTOC_VERSION:-}" ] || [ -z "${PROTOC_SHA256_X86_64:-}" ] || [ -z "${PROTOC_SHA256_AARCH64:-}" ]; then \
        echo "PROTOC_VERSION, PROTOC_SHA256_X86_64 and PROTOC_SHA256_AARCH64 are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the Makefile's pins." >&2; \
        exit 1; \
    fi; \
    arch="$(uname -m)"; \
    case "$arch" in \
        x86_64) zipname="protoc-${PROTOC_VERSION}-linux-x86_64.zip"; sum="$PROTOC_SHA256_X86_64" ;; \
        aarch64) zipname="protoc-${PROTOC_VERSION}-linux-aarch_64.zip"; sum="$PROTOC_SHA256_AARCH64" ;; \
        *) echo "no pinned protoc release for $arch" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o "/tmp/$zipname" "https://github.com/protocolbuffers/protobuf/releases/download/v${PROTOC_VERSION}/$zipname"; \
    echo "$sum  /tmp/$zipname" | sha256sum -c -; \
    mkdir -p /tmp/protoc; \
    unzip -q "/tmp/$zipname" -d /tmp/protoc; \
    install -m 0755 /tmp/protoc/bin/protoc /usr/local/bin/protoc; \
    mkdir -p /usr/local/include; \
    cp -r /tmp/protoc/include/. /usr/local/include/; \
    rm -rf "/tmp/$zipname" /tmp/protoc; \
    test "$(protoc --version)" = "libprotoc ${PROTOC_VERSION}"

# NODE.JS runs the agent CLIs and the language servers below; npm is used to
# install them and removed afterwards (see the agent-CLI layer). FROM THE
# nodejs.org RELEASE TARBALL, because Debian's nodejs is a major behind the
# line the agent CLIs track. Each architecture's SHA-256 is pinned beside the
# version, as the release's SHASUMS256.txt publishes it (toolchain.mk NODE_*).
ARG NODE_VERSION
ARG NODE_SHA256_X86_64
ARG NODE_SHA256_AARCH64
RUN set -eux; \
    if [ -z "${NODE_VERSION:-}" ] || [ -z "${NODE_SHA256_X86_64:-}" ] || [ -z "${NODE_SHA256_AARCH64:-}" ]; then \
        echo "NODE_VERSION, NODE_SHA256_X86_64 and NODE_SHA256_AARCH64 are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the repository's pins." >&2; \
        exit 1; \
    fi; \
    case "$(uname -m)" in \
        x86_64) platform="linux-x64"; sum="$NODE_SHA256_X86_64" ;; \
        aarch64) platform="linux-arm64"; sum="$NODE_SHA256_AARCH64" ;; \
        *) echo "no pinned node release for $(uname -m)" >&2; exit 1 ;; \
    esac; \
    tarball="node-${NODE_VERSION}-${platform}.tar.xz"; \
    curl -fsSL -o "/tmp/$tarball" "https://nodejs.org/dist/${NODE_VERSION}/$tarball"; \
    echo "$sum  /tmp/$tarball" | sha256sum -c -; \
    tar -xJf "/tmp/$tarball" -C /usr/local --strip-components=1 --no-same-owner; \
    rm -f "/tmp/$tarball" /usr/local/CHANGELOG.md /usr/local/README.md /usr/local/LICENSE; \
    test "$(node --version)" = "${NODE_VERSION}"

# NODE 26'S BUILT-IN WEB STORAGE IS TURNED OFF. Node 26 defines a global
# localStorage that shadows jsdom's window.localStorage, so a project's jsdom
# web tests see Node's store and fail (go-xkms: 90 of 111, #2391). The flag
# keeps the pinned Node and drops only that global. /etc/profile resets PATH,
# not NODE_OPTIONS, so the `sh -lc` the agent runs keeps it; the toolchain
# probe checks that localStorage is undefined.
ENV NODE_OPTIONS=--no-experimental-webstorage

# THE RELEASE-BINARY LANGUAGE SERVERS serena drives: clangd (C/C++),
# rust-analyzer (Rust) and marksman (markdown). Each from its project's own
# release, its SHA-256 per architecture pinned beside the version as the
# release's asset digest publishes it (toolchain.mk), checked here.
#
# clangd ships only bin/clangd and its builtin headers (lib/clang/<major>/
# include) from the release's 220 MB: the rest is compiler-rt, which a
# language server never links. clangd publishes no aarch64 Linux build, so an
# aarch64 image takes Debian's clangd instead, at the same /usr/local/bin path
# serena's settings name.
#
# rust-analyzer runs WITHOUT cargo: there is no Rust toolchain here, so it
# reads a crate's syntax -- symbols, definitions, references within the
# workspace -- and logs that it cannot load the sysroot. That is what serena
# needs; a project that builds Rust installs rustup with sudo.
ARG CLANGD_VERSION
ARG CLANGD_SHA256_X86_64
ARG RUST_ANALYZER_VERSION
ARG RUST_ANALYZER_SHA256_X86_64
ARG RUST_ANALYZER_SHA256_AARCH64
ARG MARKSMAN_VERSION
ARG MARKSMAN_SHA256_X86_64
ARG MARKSMAN_SHA256_AARCH64
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eux; \
    for pin in CLANGD_VERSION CLANGD_SHA256_X86_64 RUST_ANALYZER_VERSION RUST_ANALYZER_SHA256_X86_64 RUST_ANALYZER_SHA256_AARCH64 \
               MARKSMAN_VERSION MARKSMAN_SHA256_X86_64 MARKSMAN_SHA256_AARCH64; do \
        if [ -z "$(printenv "$pin")" ]; then \
            echo "$pin is a required build argument. Build with 'make build-worker-image', which passes the repository's pins." >&2; \
            exit 1; \
        fi; \
    done; \
    case "$(uname -m)" in \
        x86_64) ra="x86_64-unknown-linux-gnu"; ra_sum="$RUST_ANALYZER_SHA256_X86_64"; mk="linux-x64"; mk_sum="$MARKSMAN_SHA256_X86_64" ;; \
        aarch64) ra="aarch64-unknown-linux-gnu"; ra_sum="$RUST_ANALYZER_SHA256_AARCH64"; mk="linux-arm64"; mk_sum="$MARKSMAN_SHA256_AARCH64" ;; \
        *) echo "no pinned language-server releases for $(uname -m)" >&2; exit 1 ;; \
    esac; \
    if [ "$(uname -m)" = x86_64 ]; then \
        zipname="clangd-linux-${CLANGD_VERSION}.zip"; \
        curl -fsSL -o "/tmp/$zipname" "https://github.com/clangd/clangd/releases/download/${CLANGD_VERSION}/$zipname"; \
        echo "$CLANGD_SHA256_X86_64  /tmp/$zipname" | sha256sum -c -; \
        unzip -q "/tmp/$zipname" "clangd_${CLANGD_VERSION}/bin/clangd" "clangd_${CLANGD_VERSION}/lib/clang/*/include/*" -d /tmp/clangd; \
        mkdir -p /opt/clangd; \
        cp -r "/tmp/clangd/clangd_${CLANGD_VERSION}/bin" "/tmp/clangd/clangd_${CLANGD_VERSION}/lib" /opt/clangd/; \
        ln -s /opt/clangd/bin/clangd /usr/local/bin/clangd; \
        rm -rf "/tmp/$zipname" /tmp/clangd; \
        clangd --version | grep -qF "clangd version ${CLANGD_VERSION}"; \
    else \
        export DEBIAN_FRONTEND=noninteractive; \
        if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
        apt-get update; \
        apt-get install -y --no-install-recommends clangd; \
        rm -rf /var/lib/apt/lists/*; \
        rm -f /etc/apt/apt.conf.d/99devcache-proxy; \
        ln -s /usr/bin/clangd /usr/local/bin/clangd; \
        clangd --version; \
    fi; \
    curl -fsSL -o /tmp/rust-analyzer.gz "https://github.com/rust-lang/rust-analyzer/releases/download/${RUST_ANALYZER_VERSION}/rust-analyzer-${ra}.gz"; \
    echo "$ra_sum  /tmp/rust-analyzer.gz" | sha256sum -c -; \
    gunzip -c /tmp/rust-analyzer.gz > /usr/local/bin/rust-analyzer; \
    chmod 0755 /usr/local/bin/rust-analyzer; \
    rm -f /tmp/rust-analyzer.gz; \
    rust-analyzer --version; \
    curl -fsSL -o /tmp/marksman "https://github.com/artempyanykh/marksman/releases/download/${MARKSMAN_VERSION}/marksman-${mk}"; \
    echo "$mk_sum  /tmp/marksman" | sha256sum -c -; \
    install -m 0755 /tmp/marksman /usr/local/bin/marksman; \
    rm -f /tmp/marksman; \
    test "$(marksman --version)" = "${MARKSMAN_VERSION}"

# NPM, AND THE npm-PUBLISHED LANGUAGE SERVERS serena drives: pyright (Python),
# typescript-language-server with the TypeScript it drives (TypeScript and
# JavaScript), bash-language-server and yaml-language-server. Each at its pin
# (toolchain.mk), into a prefix of their own rather than the global one, so
# they are serena's servers and not tools a project's build picks up: serena's
# settings name their bin/ paths (the serena block below).
#
# TYPESCRIPT STAYS ON 6.x: typescript-language-server drives tsserver.js, which
# TypeScript 7 (the native rewrite) no longer ships. The server resolves
# `typescript` from its own prefix, where this install puts it.
#
# DEVCACHE_NPM_REGISTRY: the fleet's npm cache (devops.md section 2a). NO
# DEFAULT and NEVER a build arg or an ENV, for the same reason as the Go
# caches above: it arrives as the BuildKit secret devcache_npm_registry.
# devcache-env (installed earlier in this stage) sets npm_config_registry
# only when it is set and the cache answers; unset or unreachable, npm keeps
# its own default registry. It is eval'd in every RUN that installs from npm.
#
# NPM IS A BUILD TOOL HERE. It is upgraded to NPM_VERSION because npm 12 is
# what runs the agent-CLI install below with --allow-scripts. The agent-CLI
# layer removes npm, npx and corepack after the last global install, so the
# image ships node without npm, and a project's own npm build does not run in
# it.
ARG NPM_VERSION
ARG PYRIGHT_VERSION
ARG TYPESCRIPT_VERSION
ARG TYPESCRIPT_LANGUAGE_SERVER_VERSION
ARG BASH_LANGUAGE_SERVER_VERSION
ARG YAML_LANGUAGE_SERVER_VERSION
RUN --mount=type=secret,id=devcache_npm_registry \
    set -eux; \
    for pin in NPM_VERSION PYRIGHT_VERSION TYPESCRIPT_VERSION TYPESCRIPT_LANGUAGE_SERVER_VERSION BASH_LANGUAGE_SERVER_VERSION YAML_LANGUAGE_SERVER_VERSION; do \
        if [ -z "$(printenv "$pin")" ]; then \
            echo "$pin is a required build argument. Build with 'make build-worker-image', which passes the repository's pins." >&2; \
            exit 1; \
        fi; \
    done; \
    { set +x; } 2>/dev/null; \
    DEVCACHE_NPM_REGISTRY="$(cat /run/secrets/devcache_npm_registry 2>/dev/null || :)"; export DEVCACHE_NPM_REGISTRY; \
    eval "$(devcache-env)"; \
    unset DEVCACHE_NPM_REGISTRY; \
    set -x; \
    npm install -g "npm@${NPM_VERSION}"; \
    test "$(npm --version)" = "${NPM_VERSION}"; \
    npm install -g --prefix /opt/serena/language-servers \
        "pyright@${PYRIGHT_VERSION}" \
        "typescript@${TYPESCRIPT_VERSION}" \
        "typescript-language-server@${TYPESCRIPT_LANGUAGE_SERVER_VERSION}" \
        "bash-language-server@${BASH_LANGUAGE_SERVER_VERSION}" \
        "yaml-language-server@${YAML_LANGUAGE_SERVER_VERSION}"; \
    npm cache clean --force; \
    for server in pyright-langserver typescript-language-server bash-language-server yaml-language-server; do \
        test -x "/opt/serena/language-servers/bin/$server"; \
    done; \
    /opt/serena/language-servers/bin/typescript-language-server --version

# The agents themselves, exactly as deployments/agents/claude-code and
# deployments/agents/codex install them.
#
# BOTH CLIs, ONE IMAGE, DELIBERATELY. This image hosts two roles — the worker
# that writes a change and the reviewer that judges it — and
# ReviewPolicy.RequireIndependentReviewer refuses an approval from the model
# family that wrote the code, so on any one project the two roles are never the
# same CLI. What they need FROM THE IMAGE is identical: git, a real checkout,
# the non-root agent user, the sudo grant and the workspace contract. A second
# Dockerfile would duplicate every one of those and then drift from this one.
# ReviewerConfig.Image stays a separate field so a project MAY differ; the
# default is that it does not.
#
# PINNED, AND THE PIN IS WHAT MOVES. The two CLIs are installed at the exact
# versions passed in, never at @latest: an image that installs @latest cannot
# be rebuilt to the same bytes, and nobody could say which CLI a bound image
# carries. Keeping them current is the daemon's job, not the build's — its
# worker image refresh (pkg/sdlc/workerimage, docs/software-factory/
# worker-image.md) reads the npm registry, rebuilds this file with the newer
# versions, gates the result and only then rebinds projects to it. The
# versions are recorded as labels below, which is how that refresh knows what
# a bound image carries without running it.
#
# ONE PACKAGE MAY RUN ITS INSTALL SCRIPT. npm 12 runs no install-time script
# a package does not name on --allow-scripts. Claude Code needs its own: its
# postinstall (install.cjs, offline) puts the native binary from its platform
# package (@anthropic-ai/claude-code-linux-*) over the bin/claude placeholder,
# and without it `claude` only reports "native binary not installed". The
# allowance names that package at its pin, so no other package, nor another
# version of this one, runs a script. Codex needs none: its native binaries
# arrive as plain platform packages. Gemini needs none either:
# @google/gemini-cli declares no scripts, and the optional dependencies that
# do (node-pty, @github/keytar) are skipped without them -- the pty arrives
# prebuilt as the @lydell/node-pty-linux-* platform package. The npm and language-server installs
# above need none either; the only script in their tree is fsevents, which is
# macOS-only and never installed here.
#
# THE ABSENCE CHECK FORGETS THE SHELL'S COMMAND HASH FIRST. This RUN's shell
# (dash) ran npm above and remembers /usr/local/bin/npm; dash's `command -v`
# answers from that table without looking at the file, so after the removal
# it still names the deleted path. `hash -r` empties the table, and the check
# then searches the PATH as a fresh shell would. A tool it still finds is
# printed with its file and the Debian package that owns it, if any.
ARG CLAUDE_CODE_VERSION
ARG CODEX_VERSION
ARG GEMINI_CLI_VERSION
RUN --mount=type=secret,id=devcache_npm_registry \
    set -eux; \
    if [ -z "${CLAUDE_CODE_VERSION:-}" ] || [ -z "${CODEX_VERSION:-}" ] || [ -z "${GEMINI_CLI_VERSION:-}" ]; then \
        echo "CLAUDE_CODE_VERSION, CODEX_VERSION and GEMINI_CLI_VERSION are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the Makefile's pins." >&2; \
        exit 1; \
    fi; \
    { set +x; } 2>/dev/null; \
    DEVCACHE_NPM_REGISTRY="$(cat /run/secrets/devcache_npm_registry 2>/dev/null || :)"; export DEVCACHE_NPM_REGISTRY; \
    eval "$(devcache-env)"; \
    unset DEVCACHE_NPM_REGISTRY; \
    set -x; \
    npm install -g --allow-scripts="@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
        "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" "@openai/codex@${CODEX_VERSION}" \
        "@google/gemini-cli@${GEMINI_CLI_VERSION}"; \
    npm cache clean --force; \
    claude --version; \
    codex --version; \
    gemini --version; \
    rm -rf /usr/local/lib/node_modules/npm /usr/local/lib/node_modules/corepack /root/.npm /root/.cache/node; \
    rm -f /usr/local/bin/npm /usr/local/bin/npx /usr/local/bin/corepack; \
    hash -r; \
    for tool in npm npx corepack; do \
        if found="$(command -v "$tool")"; then \
            echo "$tool is still on the PATH after its removal: $found" >&2; \
            ls -l "$found" >&2 || :; \
            dpkg -S "$(readlink -f "$found")" >&2 || :; \
            exit 1; \
        fi; \
    done; \
    node --version; \
    claude --version

# OPENCODE, the third agent CLI: the one a fleet node drives against a LOCAL
# model server, where claude and codex drive hosted ones. A node that serves
# the local review model advertises the "opencode" backend, and a reviewer
# placed there runs this binary in this image -- so an image without it is a
# node that advertises a backend it cannot run.
#
# FROM THE RELEASE TARBALL, NOT FROM npm. opencode ships as one Bun binary per
# platform, and the glibc build is the one this Debian image runs.
# The version and each architecture's SHA-256 are the repository's pins
# (pkg/version/toolchain.mk: OPENCODE_VERSION, OPENCODE_SHA256_*), taken from
# the digests the release itself publishes and passed in by `make
# build-worker-image` and the daemon's refresh with no default here, for the
# same reason as every other pin: a default is a second copy that drifts. The
# digest is CHECKED, so a tarball that is not the release's fails the build.
ARG OPENCODE_VERSION
ARG OPENCODE_SHA256_X86_64
ARG OPENCODE_SHA256_AARCH64
RUN set -eux; \
    if [ -z "${OPENCODE_VERSION:-}" ] || [ -z "${OPENCODE_SHA256_X86_64:-}" ] || [ -z "${OPENCODE_SHA256_AARCH64:-}" ]; then \
        echo "OPENCODE_VERSION, OPENCODE_SHA256_X86_64 and OPENCODE_SHA256_AARCH64 are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the repository's pins." >&2; \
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
    echo "$sum  /tmp/$tarball" | sha256sum -c -; \
    mkdir -p /tmp/opencode; \
    tar -xzf "/tmp/$tarball" -C /tmp/opencode; \
    install -m 0755 /tmp/opencode/opencode /usr/local/bin/opencode; \
    rm -rf "/tmp/$tarball" /tmp/opencode; \
    # opencode 2.x prints "opencode vX.Y.Z"; the check strips that prefix and the v.
    test "$(opencode --version | sed -e 's/^opencode //' -e 's/^v//')" = "${OPENCODE_VERSION#v}"

# GH, the GitHub CLI, for the GitHub mirror and release work an agent does in
# this image. FROM THE RELEASE TARBALL, as opencode above: the version and each
# architecture's SHA-256 are the repository's pins (pkg/version/toolchain.mk:
# GH_VERSION, GH_SHA256_*), taken from the release's gh_<version>_checksums.txt
# and passed in with no default here. The digest is CHECKED. No credential is
# baked in: gh reads GH_TOKEN from the job that runs it.
ARG GH_VERSION
ARG GH_SHA256_X86_64
ARG GH_SHA256_AARCH64
RUN set -eux; \
    if [ -z "${GH_VERSION:-}" ] || [ -z "${GH_SHA256_X86_64:-}" ] || [ -z "${GH_SHA256_AARCH64:-}" ]; then \
        echo "GH_VERSION, GH_SHA256_X86_64 and GH_SHA256_AARCH64 are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the repository's pins." >&2; \
        exit 1; \
    fi; \
    arch="$(uname -m)"; \
    case "$arch" in \
        x86_64) platform="linux_amd64"; sum="$GH_SHA256_X86_64" ;; \
        aarch64) platform="linux_arm64"; sum="$GH_SHA256_AARCH64" ;; \
        *) echo "no pinned gh release for $arch" >&2; exit 1 ;; \
    esac; \
    dir="gh_${GH_VERSION#v}_${platform}"; \
    tarball="${dir}.tar.gz"; \
    curl -fsSL -o "/tmp/$tarball" "https://github.com/cli/cli/releases/download/${GH_VERSION}/$tarball"; \
    echo "$sum  /tmp/$tarball" | sha256sum -c -; \
    tar -xzf "/tmp/$tarball" -C /tmp; \
    install -m 0755 "/tmp/$dir/bin/gh" /usr/local/bin/gh; \
    rm -rf "/tmp/$tarball" "/tmp/$dir"; \
    gh --version | head -n 1 | grep -qF "gh version ${GH_VERSION#v} "

# GITLEAKS, the credential scanner the ai-native diff guard runs on every pushed
# diff inside this image (pkg/sdlc/diff_guard.go; a missing scanner parks the
# task). BUILT FROM SOURCE in the toolchain stage at the repository's pin
# (pkg/version/toolchain.mk GITLEAKS_VERSION, the version CI runs) with this
# image's Go and the GO_TOOL_DEPENDENCY_FLOORS, every module verified against
# the checksum database: the release binaries are linked with a Go and
# dependencies that carry fixed CVEs, which the trivy gate refuses. Only the
# binary is copied here; the build proves it reports the pinned version.
ARG GITLEAKS_VERSION
COPY --from=toolchain --chown=root:root --chmod=0755 /toolchain/gitleaks/gitleaks /usr/local/bin/gitleaks
RUN set -eux; \
    if [ -z "${GITLEAKS_VERSION:-}" ]; then \
        echo "GITLEAKS_VERSION is a required build argument." >&2; \
        echo "Build with 'make build-worker-image', which passes the repository's pins." >&2; \
        exit 1; \
    fi; \
    test "$(gitleaks version | sed -e 's/^v//')" = "${GITLEAKS_VERSION#v}"

# THE GUARD'S OWN GITLEAKS CONFIG (image.go GitleaksGuardDir). The pushed-diff
# guard passes --config and --gitleaks-ignore-path from here and scans with
# this directory as its source, so a .gitleaks.toml or .gitleaksignore in the
# worker's checkout is never read. gitleaks.toml extends gitleaks' built-in
# rules and allowlists nothing; .gitleaksignore is empty. Root-owned, written
# here because the image builds from an empty context. The build proves the
# config parses.
COPY <<'GITLEAKS_GUARD_TOML' /etc/quicbaas/gitleaks/gitleaks.toml
# The ai-native pushed-diff guard's gitleaks configuration: the built-in
# rules, nothing allowlisted.
[extend]
useDefault = true
GITLEAKS_GUARD_TOML
RUN set -eux; \
    : > /etc/quicbaas/gitleaks/.gitleaksignore; \
    chown -R root:root /etc/quicbaas/gitleaks; \
    chmod 0755 /etc/quicbaas /etc/quicbaas/gitleaks; \
    chmod 0644 /etc/quicbaas/gitleaks/gitleaks.toml /etc/quicbaas/gitleaks/.gitleaksignore; \
    gitleaks dir --no-banner --exit-code 1 --config /etc/quicbaas/gitleaks/gitleaks.toml --gitleaks-ignore-path /etc/quicbaas/gitleaks /etc/quicbaas/gitleaks

# THE PROFILE HOOKS (image.go HooksDir, LabelHooks). The pre-commit below
# refuses a commit that breaks the task's profile: a protected path, a
# credential, unformatted code, or a bug fix that changes a test the base
# holds. THE IMAGE ONLY CARRIES THEM: git's system configuration does not name
# this directory. The runner hands an ai-native worker core.hooksPath and the
# task's settings in the environment, where they also outrank a core.hooksPath
# of the repository, and any other container's git runs as if the hooks were
# not here. The other hook names are links to pre-commit, which hands each on to
# the repository's own hook. Claude Code reads its managed settings file before
# any other, so its edit tools refuse a protected path and a locked test before
# the file is written.
#
# The hooks are feedback, never the proof: the agent has sudo in this
# container, and git has --no-verify. The daemon's own check of the pushed diff
# decides (pkg/sdlc/diff_guard.go).
#
# hooks/ beside this file holds the source. Each file is written here again
# because the image builds from an empty context, and a test compares the two.
COPY --chown=root:root --chmod=0555 <<'END_COMMON' /etc/quicbaas/hooks/common.sh
# shellcheck shell=bash disable=SC2034 # a sourcing hook reads what is set here
# What the profile hooks share. Each hook sources this file; it is not run.
#
# A hook refuses with exit status 2, the one status Claude Code reads as "do
# not run this edit"; git reads any status but 0 as a refusal. An error of the
# hook itself is a refusal too, never a pass.

set -uo pipefail

rule=${0##*/}
rule=${rule%.sh}
refused=0
scratch=
worktree=
git_dir=

# refuse prints one line that names the rule, and lets the hook go on so that
# it can name every refusal.
refuse() {
    printf '%s: refused: %s\n' "$rule" "$1" >&2
    refused=1
}

# die refuses for an error of the hook itself.
die() {
    refuse "$1"
    exit 2
}

# finish removes what the hook made and makes every failure status 2.
finish() {
    local status=$?
    trap - EXIT
    if [ -n "$worktree" ]; then
        git --git-dir="$git_dir" worktree remove --force "$worktree" >/dev/null 2>&1
        rm -rf -- "${worktree:?}" || status=2
    fi
    if [ -n "$scratch" ]; then
        rm -rf -- "${scratch:?}" || status=2
    fi
    if [ "$status" -ne 0 ] || [ "$refused" -ne 0 ]; then
        exit 2
    fi
    exit 0
}
trap finish EXIT
trap 'exit 2' HUP INT TERM

# quoted prints a path or a command on one line, whatever it holds.
quoted() { printf '%q' "$1"; }

# read_list NAME ARRAY reads the setting NAME, a JSON list of strings, into
# ARRAY. An unset or empty setting is an empty list.
read_list() {
    local -n list_ref=$2
    local value=${!1:-}
    list_ref=()
    [ -n "$value" ] || return 0
    jq -es 'length == 1 and (.[0] | type == "array" and all(.[]; type == "string"))' \
        <<<"$value" >/dev/null 2>&1 || die "$1 is not a JSON list of strings, or jq cannot run"
    mapfile -d '' -t list_ref < <(jq --raw-output0 '.[]' <<<"$value" 2>/dev/null)
    wait "$!" || die "$1 cannot be read"
}

# covered PATH ENTRY... reports whether an entry covers PATH: an entry that ends
# in "/" is a prefix, any other is one exact path, and a blank one matches
# nothing.
covered() {
    local LC_ALL=C path=$1 entry
    shift
    for entry in "$@"; do
        [[ $entry =~ [^[:space:]] ]] || continue
        if [[ $path == "$entry" ]] || [[ $entry == */ && $path == "$entry"* ]]; then
            return 0
        fi
    done
    return 1
}

# read_head sets parent to the commit the staged change is judged against, or
# to nothing for the first commit of a repository, and against to its tree.
read_head() {
    local branch
    if parent=$(git rev-parse --verify --quiet 'HEAD^{commit}'); then
        against=$parent
        return 0
    fi
    parent=
    branch=$(git symbolic-ref --quiet HEAD) || die "HEAD cannot be read"
    if git show-ref --verify --quiet "$branch"; then
        die "HEAD names no commit"
    fi
    against=$(git hash-object -t tree /dev/null) || die "git cannot name the empty tree"
}

# staged_paths ARRAY TREE [OPTION...] lists every path the index changes
# against TREE. A rename is a delete and an add, so both of its sides are listed.
staged_paths() {
    local -n paths_ref=$1
    local tree=$2
    shift 2
    mapfile -d '' -t paths_ref < <(git --no-replace-objects diff-index --cached -z --no-renames \
        --no-relative --ignore-submodules=none --name-only "$@" "$tree" -- 2>/dev/null)
    wait "$!" || die "git cannot list the staged change"
}

# snapshot sets commit to a commit of the staged tree on top of HEAD. It is on
# no branch. It is made from a copy of the index, so the index is not written.
# commit is empty when nothing is staged.
snapshot() {
    local index tree held
    read_head
    index=$(git rev-parse --path-format=absolute --git-path index) || die "git cannot name the index"
    git_dir=$(git rev-parse --absolute-git-dir) || die "git cannot name the repository"
    scratch=$(mktemp -d) || die "no scratch directory can be made"
    if [ -e "$index" ]; then
        cp -- "$index" "$scratch/index" || die "the index cannot be copied"
    fi
    tree=$(GIT_INDEX_FILE=$scratch/index git write-tree 2>/dev/null) || die "git cannot write the staged tree"
    held=$(git rev-parse --verify --quiet "$against^{tree}") || die "the tree of HEAD cannot be read"
    commit=
    [ "$tree" != "$held" ] || return 0
    commit=$(GIT_AUTHOR_NAME=hook GIT_AUTHOR_EMAIL=hook@invalid GIT_COMMITTER_NAME=hook GIT_COMMITTER_EMAIL=hook@invalid \
        git commit-tree ${parent:+-p "$parent"} -m "$rule" "$tree" 2>/dev/null) || die "git cannot commit the staged tree"
}

# leave_git_environment drops what git set for the commit that runs the hook
# (its index above all), so a command run from here cannot write to it. The
# container's own git configuration stays: a project's private modules are
# reached through GIT_CONFIG_COUNT, and a lint command needs them.
leave_git_environment() {
    local names name
    names=$(git rev-parse --local-env-vars) || die "git cannot name its environment"
    for name in $names; do
        [ "$name" = GIT_CONFIG_COUNT ] || unset "$name"
    done
}

# read_edit reads the tool call an agent CLI sends on standard input and sets
# edit_roots and edit_paths: each repository and the path in it that the edit
# writes. A symbolic link is judged under its own name and under the file it
# leads to. A file in no repository gives none.
read_edit() {
    local fields file folder real candidate top
    edit_roots=()
    edit_paths=()
    leave_git_environment
    mapfile -d '' -t fields < <(jq --raw-output0 '
        (.tool_input.file_path // .tool_input.notebook_path | strings | select(. != "")),
        (.cwd // "" | strings)' 2>/dev/null)
    wait "$!" || die "the tool call cannot be read"
    [ "${#fields[@]}" -eq 2 ] || die "the tool call names no file"
    file=${fields[0]}
    if [[ $file != /* ]]; then
        [ -n "${fields[1]}" ] || die "the tool call names a relative file and no directory"
        file=${fields[1]}/$file
    fi
    IFS= read -r -d '' folder < <(realpath -z -m -- "${file%/*}/") || die "the edited file cannot be resolved"
    IFS= read -r -d '' real < <(realpath -z -m -- "$file") || die "the edited file cannot be resolved"
    for candidate in "${folder%/}/${file##*/}" "$real"; do
        top=${candidate%/*}
        while [ -n "$top" ] && [ ! -e "$top/.git" ]; do
            top=${top%/*}
        done
        [ -e "$top/.git" ] || continue
        [ "$(git -C "$top/" rev-parse --is-inside-work-tree 2>/dev/null)" = true ] ||
            die "git cannot read the repository of $(quoted "$candidate")"
        edit_roots+=("$top/")
        edit_paths+=("${candidate#"$top"/}")
        [ "$candidate" != "$real" ] || break
    done
}

# inert ends a hook whose setting is unset. An agent CLI's tool call is read to
# its end first, so the CLI does not write to a closed pipe.
inert() {
    if [ "${1:-}" = --edit ]; then
        cat >/dev/null
    fi
    exit 0
}
END_COMMON
COPY --chown=root:root --chmod=0555 <<'END_PROTECTED_PATHS' /etc/quicbaas/hooks/protected-paths.sh
#!/bin/bash
# Refuses a change to a path the project's profile protects.
#
#   protected-paths.sh          judges the staged change against HEAD
#   protected-paths.sh --edit   judges the one file of a tool call (standard input)
#
# QUICBAAS_HOOK_PROTECTED_PATHS is a JSON list. Unset or empty: does nothing.

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "protected-paths: refused: common.sh cannot be read" >&2; exit 2; }

[ -n "${QUICBAAS_HOOK_PROTECTED_PATHS:-}" ] || inert "$@"
protected=()
read_list QUICBAAS_HOOK_PROTECTED_PATHS protected

if [ "${1:-}" = --edit ]; then
    read_edit
    paths=(${edit_paths[@]+"${edit_paths[@]}"})
else
    read_head
    staged_paths paths "$against"
fi
for path in ${paths[@]+"${paths[@]}"}; do
    if covered "$path" ${protected[@]+"${protected[@]}"}; then
        refuse "$(quoted "$path") is a protected path of this project"
    fi
done
END_PROTECTED_PATHS
COPY --chown=root:root --chmod=0555 <<'END_CREDENTIALS' /etc/quicbaas/hooks/credentials.sh
#!/bin/bash
# Refuses a staged change that carries a credential: gitleaks over a commit of
# the staged tree, the way the daemon scans a pushed diff. The config and the
# ignore file are the image's own, never the checkout's, and what is found is
# redacted.
#
# It runs when QUICBAAS_HOOK_PROTECTED_PATHS is set: a profile that protects
# paths is the one whose diffs are scanned. Unset or empty: does nothing.

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "credentials: refused: common.sh cannot be read" >&2; exit 2; }

guard=/etc/quicbaas/gitleaks

[ -n "${QUICBAAS_HOOK_PROTECTED_PATHS:-}" ] || inert "$@"
if [ ! -r "$guard/gitleaks.toml" ] || [ ! -r "$guard/.gitleaksignore" ]; then
    die "$guard does not hold the scanner's config and ignore file"
fi
command -v gitleaks >/dev/null || die "gitleaks is not installed"
snapshot
[ -n "$commit" ] || exit 0

leave_git_environment
export GIT_DIR=$git_dir GIT_NO_REPLACE_OBJECTS=1 GIT_GRAFT_FILE=/dev/null/no-grafts \
    GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
    GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.attributesFile GIT_CONFIG_VALUE_0=/dev/null
range=${parent:+$parent..}$commit
[ "$(git rev-list --count "$range" 2>/dev/null)" = 1 ] || die "git cannot read the staged commit"
gitleaks git --no-banner --redact --exit-code 1 --config "$guard/gitleaks.toml" \
    --gitleaks-ignore-path "$guard/.gitleaksignore" \
    --report-format json --report-path "$scratch/report.json" \
    --log-opts="--text --no-textconv --no-ext-diff $range" "$guard" </dev/null >/dev/null 2>&1
status=$?
[ "$status" -ne 0 ] || exit 0
# Two strings per finding: the file, then the line and the rule.
mapfile -d '' -t findings < <(jq --raw-output0 \
    '.[] | .File, "line \(.StartLine): gitleaks rule \(.RuleID)"' "$scratch/report.json" 2>/dev/null)
wait "$!" || die "gitleaks failed with status $status"
[ "${#findings[@]}" -gt 0 ] || die "gitleaks failed with status $status"
for ((i = 0; i + 1 < ${#findings[@]}; i += 2)); do
    refuse "$(quoted "${findings[i]}") carries a credential (${findings[i + 1]})"
done
END_CREDENTIALS
COPY --chown=root:root --chmod=0555 <<'END_FORMAT_LINT' /etc/quicbaas/hooks/format-lint.sh
#!/bin/bash
# Refuses a staged change that the project's format commands would change, or
# that a format or lint command fails on. The commands run in a throwaway
# worktree of the staged tree, in the scratch directory, so the checkout and the
# folder it is in are never written. The checkout's neighbours are linked beside
# the worktree, so ../name leads where it leads from the checkout.
#
# QUICBAAS_HOOK_FORMAT and QUICBAAS_HOOK_LINT are JSON lists of shell commands.
# Unset or empty: does nothing.

# The seconds one command may run: one that hangs refuses the commit.
limit=600

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "format-lint: refused: common.sh cannot be read" >&2; exit 2; }

if [ -z "${QUICBAAS_HOOK_FORMAT:-}" ] && [ -z "${QUICBAAS_HOOK_LINT:-}" ]; then
    inert "$@"
fi
format=() lint=()
read_list QUICBAAS_HOOK_FORMAT format
read_list QUICBAAS_HOOK_LINT lint
[ $((${#format[@]} + ${#lint[@]})) -gt 0 ] || exit 0
snapshot
[ -n "$commit" ] || exit 0

checkout=$(git rev-parse --show-toplevel) || die "git cannot name the checkout"
leave_git_environment
neighbours=$scratch/tree
worktree=$neighbours/${checkout##*/}
mkdir -- "$neighbours" || die "no worktree can be made in the scratch directory"
shopt -s nullglob dotglob
for neighbour in "${checkout%/*}"/*; do
    [ "$neighbour" -ef "$checkout" ] || ln -s -- "$neighbour" "$neighbours/" ||
        die "$(quoted "$neighbour") cannot be linked beside the worktree"
done
shopt -u nullglob dotglob
git --git-dir="$git_dir" -c core.hooksPath=/dev/null worktree add --quiet --detach "$worktree" "$commit" \
    >/dev/null 2>&1 || die "git cannot check out the staged tree"

# run KIND COMMAND runs one command in the worktree and refuses when it fails or
# does not end in time. It runs without the hooks' settings: a commit the
# command makes somewhere else is not this task's.
run() {
    local status=0 started=$SECONDS
    (
        unset "${!QUICBAAS_HOOK_@}"
        cd "$worktree" && exec timeout -k 10 "$limit" sh -c "$2" </dev/null >/dev/null 2>&1
    ) || status=$?
    case $status in
    0) return 0 ;;
    124 | 137)
        if [ $((SECONDS - started)) -ge "$limit" ]; then
            refuse "the $1 command $(quoted "$2") did not finish within $limit seconds"
            return 0
        fi
        ;;
    esac
    refuse "the $1 command $(quoted "$2") failed with status $status"
}

for command in ${format[@]+"${format[@]}"}; do
    run "format" "$command"
done
[ "$refused" -eq 0 ] || exit 2
mapfile -d '' -t changed < <(git -C "$worktree" --no-replace-objects -c core.fsmonitor=false status --porcelain -z \
    --no-renames --untracked-files=all 2>/dev/null)
wait "$!" || die "git cannot list what the format commands changed"
for entry in ${changed[@]+"${changed[@]}"}; do
    refuse "$(quoted "${entry:3}") is not formatted: the project's format commands change it"
done
[ "$refused" -eq 0 ] || exit 2
for command in ${lint[@]+"${lint[@]}"}; do
    run "lint" "$command"
done
END_FORMAT_LINT
COPY --chown=root:root --chmod=0555 <<'END_TESTS_LOCKED' /etc/quicbaas/hooks/tests-locked.sh
#!/bin/bash
# Refuses a bug fix that changes, deletes or renames a test the base branch
# holds. A new test file passes, and so does a test put back to the base's
# content.
#
#   tests-locked.sh          judges the staged change against HEAD
#   tests-locked.sh --edit   judges the one file of a tool call (standard input)
#
# QUICBAAS_HOOK_BUG_FIX is 1 for a bug fix, QUICBAAS_HOOK_TEST_PATHS is a JSON
# list and QUICBAAS_HOOK_BASE_BRANCH is the base branch. Without the flag or the
# test paths: does nothing.

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "tests-locked: refused: common.sh cannot be read" >&2; exit 2; }

if [ -z "${QUICBAAS_HOOK_BUG_FIX:-}" ] || [ -z "${QUICBAAS_HOOK_TEST_PATHS:-}" ]; then
    inert "$@"
fi
[ "$QUICBAAS_HOOK_BUG_FIX" = 1 ] || die "QUICBAAS_HOOK_BUG_FIX is not 1"
tests=() staged=() changed=()
read_list QUICBAAS_HOOK_TEST_PATHS tests
base_ref=refs/remotes/origin/${QUICBAAS_HOOK_BASE_BRANCH:-}
git check-ref-format "$base_ref" 2>/dev/null || die "QUICBAAS_HOOK_BASE_BRANCH names no branch"

# read_base DIR sets base to the base branch's commit in the repository at DIR.
read_base() {
    base=$(git -C "$1" rev-parse --verify --quiet "$base_ref^{commit}") ||
        die "$base_ref is not in this repository, so the locked tests cannot be read"
}

locked() { refuse "$(quoted "$1") is a test the base branch holds, and a bug fix may only add tests"; }

if [ "${1:-}" = --edit ]; then
    read_edit
    for i in ${edit_paths[@]+"${!edit_paths[@]}"}; do
        covered "${edit_paths[i]}" ${tests[@]+"${tests[@]}"} || continue
        read_base "${edit_roots[i]}"
        held=$(GIT_LITERAL_PATHSPECS=1 git --no-replace-objects -C "${edit_roots[i]}" \
            ls-tree --full-tree --object-only "$base" -- "${edit_paths[i]}" 2>/dev/null) ||
            die "git cannot read the base branch"
        [ -z "$held" ] || locked "${edit_paths[i]}"
    done
    exit
fi

read_base .
read_head
staged_paths staged "$against"
# What the base holds and the index changes, deletes or renames away.
staged_paths changed "$base" --diff-filter=a
declare -A differs=()
for path in ${changed[@]+"${changed[@]}"}; do
    differs["x$path"]=1
done
for path in ${staged[@]+"${staged[@]}"}; do
    if [ -n "${differs["x$path"]:-}" ] && covered "$path" ${tests[@]+"${tests[@]}"}; then
        locked "$path"
    fi
done
END_TESTS_LOCKED
COPY --chown=root:root --chmod=0555 <<'END_PRE_COMMIT' /etc/quicbaas/hooks/pre-commit
#!/bin/bash
# The hook dispatcher of an ai-native worker, whose git reads its hooks from this
# directory: the runner sets core.hooksPath in the container's environment. Every
# other hook name git looks for here is a link to this file. As pre-commit it
# runs the four profile hooks and refuses the commit when one refuses. That
# core.hooksPath hides the repository's own hooks, so the one of this name runs
# last, with the same arguments and input, and its status is the answer.

set -uo pipefail
here=${BASH_SOURCE[0]%/*}
name=${0##*/}

if [ "$name" = pre-commit ]; then
    status=0
    for hook in protected-paths credentials tests-locked format-lint; do
        "$here/$hook.sh" || status=1
    done
    [ "$status" -eq 0 ] || exit 1
fi

# The directory git reads without the runner's setting: the one the repository
# or the user configures (husky and lefthook do), or the repository's own.
# git init makes HEAD through reference-transaction, before git can read the
# repository: only the hooks its template put there can be the repository's.
if [ "$name" = reference-transaction ] && [ -n "${GIT_DIR:-}" ] && [ ! -e "$GIT_DIR/HEAD" ]; then
    own=$GIT_DIR/hooks
else
    own=$(env -u GIT_CONFIG_COUNT git config --type=path --get core.hooksPath)
    case $? in
    0) ;;
    1) own=$(git rev-parse --path-format=absolute --git-common-dir)/hooks || exit 1 ;;
    *) exit 1 ;;
    esac
fi
own=$own/$name
if [ -f "$own" ] && [ -x "$own" ] && [ ! "$own" -ef "$here/pre-commit" ]; then
    exec "$own" "$@"
fi
END_PRE_COMMIT
COPY --chown=root:root --chmod=0644 <<'CLAUDE_MANAGED_SETTINGS' /etc/claude-code/managed-settings.json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit|MultiEdit|Write|NotebookEdit",
        "hooks": [
          {
            "type": "command",
            "command": "/etc/quicbaas/hooks/protected-paths.sh --edit"
          },
          {
            "type": "command",
            "command": "/etc/quicbaas/hooks/tests-locked.sh --edit"
          }
        ]
      }
    ]
  }
}
CLAUDE_MANAGED_SETTINGS
RUN set -eux; \
    chown -R root:root /etc/quicbaas/hooks /etc/claude-code; \
    chmod 0755 /etc/quicbaas /etc/quicbaas/hooks /etc/claude-code; \
    for hook in /etc/quicbaas/hooks/*; do bash -n "$hook"; done; \
    test "$(printf '["a"]' | jq --raw-output0 '.[]' | wc -c)" = 2; \
    jq -e '.hooks.PreToolUse | length > 0' /etc/claude-code/managed-settings.json >/dev/null; \
    for name in applypatch-msg pre-applypatch post-applypatch pre-merge-commit \
        prepare-commit-msg commit-msg post-commit pre-rebase post-checkout post-merge \
        post-rewrite pre-push pre-auto-gc reference-transaction post-index-change \
        pre-receive update post-receive post-update sendemail-validate; do \
        ln -s pre-commit "/etc/quicbaas/hooks/$name"; \
    done; \
    if git config --system --get core.hooksPath; then exit 1; fi

# RUBY-LSP, Ruby's language server: a gem, installed against Debian's ruby at
# its pin (toolchain.mk RUBY_LSP_VERSION), into /usr/local/bin where serena
# finds it on the PATH. Offline and with an empty HOME it cannot compose a
# bundle for a project and falls back to the gems installed here -- which is
# all reading by symbol needs. It re-execs through `bundle`, which is Debian's
# ruby-bundler, installed above.
ARG RUBY_LSP_VERSION
RUN set -eux; \
    if [ -z "${RUBY_LSP_VERSION:-}" ]; then \
        echo "RUBY_LSP_VERSION is a required build argument." >&2; \
        echo "Build with 'make build-worker-image', which passes the repository's pins." >&2; \
        exit 1; \
    fi; \
    gem install --no-document ruby-lsp -v "${RUBY_LSP_VERSION}"; \
    rm -rf "$(gem env gemdir)/cache"; \
    test "$(ruby-lsp --version)" = "${RUBY_LSP_VERSION}"

# UV, which installs serena below and is on the PATH for a Python project.
# From its release tarball -- Debian packages no uv -- with each
# architecture's SHA-256 pinned beside the version, as the release's own
# .sha256 files publish it (toolchain.mk UV_*).
ARG UV_VERSION
ARG UV_SHA256_X86_64
ARG UV_SHA256_AARCH64
RUN set -eux; \
    if [ -z "${UV_VERSION:-}" ] || [ -z "${UV_SHA256_X86_64:-}" ] || [ -z "${UV_SHA256_AARCH64:-}" ]; then \
        echo "UV_VERSION, UV_SHA256_X86_64 and UV_SHA256_AARCH64 are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the repository's pins." >&2; \
        exit 1; \
    fi; \
    case "$(uname -m)" in \
        x86_64) target="x86_64-unknown-linux-gnu"; sum="$UV_SHA256_X86_64" ;; \
        aarch64) target="aarch64-unknown-linux-gnu"; sum="$UV_SHA256_AARCH64" ;; \
        *) echo "no pinned uv release for $(uname -m)" >&2; exit 1 ;; \
    esac; \
    tarball="uv-${target}.tar.gz"; \
    curl -fsSL -o "/tmp/$tarball" "https://github.com/astral-sh/uv/releases/download/${UV_VERSION}/$tarball"; \
    echo "$sum  /tmp/$tarball" | sha256sum -c -; \
    tar -xzf "/tmp/$tarball" -C /tmp; \
    install -m 0755 "/tmp/uv-${target}/uv" "/tmp/uv-${target}/uvx" /usr/local/bin/; \
    rm -rf "/tmp/$tarball" "/tmp/uv-${target}"; \
    test "$(uv --version | cut -d' ' -f2)" = "${UV_VERSION}"

# SERENA, the semantic code-retrieval MCP server, so an agent reads this
# codebase by symbol instead of by whole file.
#
# INSTALLED AT BUILD TIME, NOT RUN THROUGH `uvx --from git+...`. That is how a
# developer runs serena on a workstation, and it is wrong here twice over: a
# sandboxed spawn is not promised egress to GitHub, and a clone-per-spawn makes
# every session pay for it and fail whenever the network does. `uv tool install`
# resolves it once, into the image, at a pinned tag, against Debian's python3.
#
# PINNED, because an image that installs @latest cannot be rebuilt to the same
# bytes, and an agent's search behaviour changing under a rebuild is a change
# nobody authored.
#
# THE LANGUAGE SERVERS IT DRIVES ARE BAKED IN, not left to serena's on-demand
# download: gopls (copied from the toolchain stage below), the npm servers,
# clangd, rust-analyzer, marksman and ruby-lsp, all installed above. The
# settings block after this one is what makes serena use them.
ARG SERENA_VERSION
# SERENA_DEPENDENCY_FLOORS raises a dependency in serena's own `uv tool
# install` environment past a fixed CVE that trivy reads out of the installed
# package list the same way it reads a Go binary's module list -- urllib3 <
# 2.8.0 (go-quicbaas#1161). Space-separated requirement specifiers (toolchain.mk
# SERENA_DEPENDENCY_FLOORS), no default for the same reason as every other
# pin: a default is a second copy that drifts.
#
# `--overrides`, NOT `--with`. serena-agent pins its dependencies EXACTLY
# (2.1.0: filelock==3.25.2), and `--with` only ADDS a constraint alongside the
# package's own declared dependencies -- uv then has two conflicting
# requirements on that package and refuses to resolve at all ("No solution found ... your
# requirements are unsatisfiable"). `--overrides <file>` REPLACES the
# declared pin instead, which is the uv analogue of what the throwaway
# module above does for gopls/gosec's go.mod requirements.
ARG SERENA_DEPENDENCY_FLOORS
# UV_TOOL_DIR IS THE ONE THAT MATTERS, AND ITS DEFAULT IS UNREADABLE HERE.
# `uv tool install` runs as root during the build, and by default puts the
# tool's virtualenv under /root/.local/share/uv/tools with the shim in
# UV_TOOL_BIN_DIR symlinked into it. /root is mode 0700, so the shim resolves to
# a path the spawn's non-root uid cannot traverse:
#
#   sh: serena: Permission denied
#
# Naming a tool directory outside /root, and making the tree world-readable
# below, is what lets the user the spawn actually runs as execute it.
ENV UV_TOOL_DIR=/opt/uv/tools \
    UV_TOOL_BIN_DIR=/usr/local/bin \
    UV_NO_PROGRESS=1
RUN set -eux; \
    if [ -z "${SERENA_VERSION:-}" ] || [ -z "${SERENA_DEPENDENCY_FLOORS:-}" ]; then \
        echo "SERENA_VERSION and SERENA_DEPENDENCY_FLOORS are required build arguments." >&2; \
        echo "Build with 'make build-worker-image', which passes the Makefile's pins." >&2; \
        exit 1; \
    fi; \
    printf '%s\n' ${SERENA_DEPENDENCY_FLOORS} > /tmp/serena-overrides.txt; \
    uv tool install --python /usr/bin/python3 \
        --from "git+https://github.com/oraios/serena@${SERENA_VERSION}" serena-agent \
        --overrides /tmp/serena-overrides.txt; \
    rm -f /tmp/serena-overrides.txt; \
    uv cache clean; \
    chmod -R a+rX /opt/uv; \
    serena --version

# SERENA'S GLOBAL LANGUAGE-SERVER SETTINGS, so a FRESH HOME USES THE BAKED-IN
# SERVERS.
#
# Serena reads ~/.serena/serena_config.yml and, when there is none -- every
# lane, whose HOME starts empty -- writes one from the template it ships. Left
# alone, that template names no server, and serena downloads each one into
# ~/.serena/language_servers on first use: a fetch per session, and a failure
# in a sandbox without egress. So the template's one `ls_specific_settings: {}`
# line is replaced with the block below, and every config serena generates
# points at the servers this image carries. Go (gopls, in GOPATH/bin), Rust
# (rust-analyzer) and Ruby (ruby-lsp) need no entry: serena runs them from the
# PATH. A project's own ls_specific_settings (.serena/project.yml) replace
# these language by language.
#
# THE COPY AT /etc/serena IS THE DOCUMENTED DEFAULT for a HOME that already
# holds a serena_config.yml, which serena never regenerates: splice the block
# into it (docs/agent-fleet/worker-image.md).
#
# THE BUILD ASSERTS THE RESULT rather than trusting the substitution: a serena
# release that reshapes its template fails the build here, and a config loaded
# under an empty HOME must carry exactly these settings.
COPY <<'SERENA_LS_SETTINGS' /etc/serena/ls_specific_settings.yml
ls_specific_settings:
  python:
    ls_path: /opt/serena/language-servers/bin/pyright-langserver
  typescript:
    ls_path: /opt/serena/language-servers/bin/typescript-language-server
  bash:
    ls_path: /opt/serena/language-servers/bin/bash-language-server
  yaml:
    ls_path: /opt/serena/language-servers/bin/yaml-language-server
  markdown:
    ls_path: /usr/local/bin/marksman
  cpp:
    ls_path: /usr/local/bin/clangd
SERENA_LS_SETTINGS
RUN set -eux; \
    serena_python=/opt/uv/tools/serena-agent/bin/python; \
    "$serena_python" -c 'import os, sys, serena; template = os.path.join(os.path.dirname(serena.__file__), "resources", "serena_config.template.yml"); text = open(template).read(); line = "\nls_specific_settings: {}\n"; text.count(line) == 1 or sys.exit("serena config template " + template + " no longer has exactly one ls_specific_settings: {} line; re-check the language-server settings"); open(template, "w").write(text.replace(line, "\n" + open("/etc/serena/ls_specific_settings.yml").read()))'; \
    chmod -R a+rX /opt/uv /etc/serena; \
    fresh_home="$(mktemp -d)"; \
    HOME="$fresh_home" "$serena_python" -c 'import json, sys; from ruamel.yaml import YAML; from serena.config.serena_config import SerenaConfig; want = YAML(typ="safe").load(open("/etc/serena/ls_specific_settings.yml"))["ls_specific_settings"]; got = json.loads(json.dumps(SerenaConfig.from_config_file().ls_specific_settings)); got == want or sys.exit("a fresh HOME does not inherit the language-server settings: " + json.dumps(got))'; \
    rm -rf "$fresh_home"

# THE MCP REGISTRATION IS NOT IN THIS IMAGE, and that is deliberate. Claude Code
# takes `--mcp-config` as "JSON files or strings" and codex takes
# `-c mcp_servers.serena.*`, so both are built in Go from the one constant that
# names the checkout root (pkg/orchestration, WorkerMCPArgs and
# SerenaCodexConfigArgs). A copy here would be a second place to change and
# nothing could check the two agreed.

COPY --from=toolchain /usr/local/go /usr/local/go

# GOPATH IS DECLARED, NOT LEFT TO $HOME.
#
# Go derives an unset GOPATH from the home directory, and the spawn does not
# promise what $HOME is inside the container. That matters because a Go
# project's `make lint` does not look for the linter on the PATH: the fleet's
# Makefiles resolve it as `$(shell go env GOPATH)/bin/golangci-lint` and `test
# -x` it (this repository's Makefile does exactly that). A binary installed on
# the PATH alone would therefore leave `make lint` still reporting the tool as
# missing. Declaring GOPATH here makes `go env GOPATH` a fixed, writable path
# that the tools live in and that the module cache can be written to, whatever
# $HOME turns out to be.
ENV GOPATH=/home/agent/go

# GOTOOLCHAIN=local: this image ships ONE toolchain, and a project whose go.mod
# asks for another fails loudly here rather than silently downloading one into
# a sandboxed container whose network policy is the operator's to decide.
#
# NODE_ENV is deliberately NOT set. The grep is GNU grep, Debian's essential
# one, because this image runs the project's own `make build` and `make test`:
# the Makefile's checks use
# --include/--exclude-dir and -E, which a minimal grep rejects, and a rejected
# grep in a `|| true` pipeline passes a security check that never ran.
ENV PATH="/usr/local/go/bin:${GOPATH}/bin:${PATH}" \
    GOTOOLCHAIN=local

# CLAUDE CODE DOES NOT UPDATE ITSELF HERE. The image is immutable: Claude Code
# is installed root-owned under /usr/local and runs as `agent`, which cannot
# write that npm prefix, so the self-updater can only fail ("Auto-update
# failed: no write permission to npm prefix", #2548). A new Claude Code comes
# only from a new image built from versions.lock. /etc/profile resets PATH
# alone, so this survives the agent's `sh -lc`.
ENV DISABLE_AUTOUPDATER=1

# ENV PATH IS NOT ENOUGH, BECAUSE THE AGENT EXECS THROUGH A LOGIN SHELL.
#
# Every tool the factory runs in this container arrives as `sh -lc <command>`.
# The -l makes it a LOGIN shell, which sources /etc/profile, which on this base
# image unconditionally assigns PATH -- for a non-root user
#     PATH="/usr/local/bin:/usr/bin:/bin:/usr/local/games:/usr/games"
# — so the PATH declared above is discarded before the command runs. Measured
# on this image: `sh -c "command -v go"` finds /usr/local/go/bin/go and
# `sh -lc "command -v go"` finds nothing.
#
# THE FAILURE IS SILENT AND IT IS NOT THE ONE YOU WOULD PREDICT. Nothing
# reports a missing toolchain: Serena's Go language server simply fails to
# start, the reviewer loses symbol and reference lookup, and it returns a
# "comment" verdict saying it could not complete the review. A comment is
# neither approve nor request-changes, so the review gate stays at
# insufficient_approvals, the delivery job waits in `reviewing` for a verdict
# that will never change, and the stall detector ends it 30 minutes later.
# Five jobs died that way before the cause was found; the symptom logged is
# "job stalled", which points at the agent rather than at PATH.
#
# Restoring it from /etc/profile.d is what survives the reset: the directory is
# sourced by /etc/profile AFTER that assignment. The sbin directories are
# appended because Debian's non-root PATH omits them, and cryptsetup -- which
# a sealed-volume task runs -- lives in /usr/sbin.
RUN printf '%s\n' \
      '# Restores the toolchain PATH that /etc/profile unconditionally clears.' \
      '# The agent runs every command as `sh -lc`, so this file is what makes' \
      '# go, gofmt, the GOPATH/bin tools and the sbin tools resolvable to it.' \
      'export PATH="/usr/local/go/bin:/home/agent/go/bin:$PATH:/usr/local/sbin:/usr/sbin:/sbin"' \
      > /etc/profile.d/10-go-toolchain.sh \
    && chmod 0644 /etc/profile.d/10-go-toolchain.sh \
    && sh -lc 'command -v go >/dev/null' \
    && sh -lc 'command -v gofmt >/dev/null' \
    && sh -lc 'command -v cryptsetup >/dev/null'

# Into GOPATH/bin, which is both what `go install` would have written and what
# the projects' Makefiles probe. The builder is the same Debian release as the
# runtime stage and the binaries are static, so they run here unchanged.
COPY --from=toolchain /toolchain/bin/ ${GOPATH}/bin/

# THE USER IS THE ONE THE SPAWN WILL RUN AS, AND IT MUST EXIST IN /etc/passwd.
#
# The ACP spawn runs a sandboxed session as the DAEMON's own uid:gid
# (acp_backend.go: `User: fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())`), so
# the container writes through the bind mount as its owner. An image whose
# /etc/passwd has no entry for that uid is not merely untidy: ssh-keygen —
# which git invokes for every `gpg.format=ssh` signature — calls getpwuid at
# start and exits "No user exists for uid" without one, so EVERY signed commit
# would fail. No NSS module in the image resolves users anywhere but
# /etc/passwd, and no entrypoint runs to add one (the spawn clears it), so the entry has to be in
# the image.
#
# Hence the build argument: `make build-worker-image` passes the building
# user's own uid:gid, which on a node that builds and runs the image is the
# daemon's. An operator building it elsewhere passes the uid the daemon runs
# as. A uid the base image already has — root, when the daemon runs as root —
# is left alone rather than duplicated.
ARG AGENT_UID=1001
ARG AGENT_GID=1001

RUN set -eu; \
    if ! getent group "${AGENT_GID}" >/dev/null; then groupadd -g "${AGENT_GID}" agent; fi; \
    if ! getent passwd "${AGENT_UID}" >/dev/null; then \
        useradd -l -m -u "${AGENT_UID}" -g "${AGENT_GID}" -d /home/agent -s /bin/bash agent; \
    fi; \
    mkdir -p /workspace "${GOPATH}/bin"; \
    chown "${AGENT_UID}:${AGENT_GID}" /workspace; \
    chown -R "${AGENT_UID}:${AGENT_GID}" "${GOPATH}"

# SERENA'S HOME IS FIXED, NOT DERIVED FROM HOME. The spawn sets HOME=/tmp and
# the probes hand each language a fresh HOME, so anything under the agent
# user's own home would never be read through ~/.serena. SERENA_HOME is where
# serena keeps serena_config.yml, its logs and its language-server resources
# whatever HOME a session has. It is declared here, after the settings check
# above, so that check still proves a config generated from a fresh HOME.
ENV SERENA_HOME=/home/agent/.serena

# SERENA'S TYPESCRIPT INSTALLATION, WHERE SERENA PINS TSSERVER FROM.
#
# A project is untrusted by default (serena's config template trusts no
# project path), and for an untrusted project serena does
# not let typescript-language-server pick a tsserver: it pins the one in its
# own TypeScript installation, under
# $SERENA_HOME/language_servers/static/TypeScriptLanguageServer/<install dir>,
# and refuses every call when that installation's typescript/lib is missing.
# The ls_path setting above does not change that path.
#
# A COPY, NOT AN npm INSTALL: npm left the image with the agent CLIs above.
# The two packages come from serena's own server prefix, at their pins, and
# the build asserts both versions.
#
# THE DIRECTORY NAME IS SERENA'S, so the build asks serena's own code for it
# rather than spelling it a second time: a serena release that renames it
# fails here instead of in the first TypeScript session.
RUN set -eux; \
    for pin in TYPESCRIPT_VERSION TYPESCRIPT_LANGUAGE_SERVER_VERSION; do \
        if [ -z "$(printenv "$pin")" ]; then \
            echo "$pin is a required build argument. Build with 'make build-worker-image', which passes the repository's pins." >&2; \
            exit 1; \
        fi; \
    done; \
    ts_lsp="$SERENA_HOME/language_servers/static/TypeScriptLanguageServer/ts-lsp"; \
    mkdir -p "$ts_lsp/node_modules/.bin"; \
    cp -a /opt/serena/language-servers/lib/node_modules/typescript /opt/serena/language-servers/lib/node_modules/typescript-language-server "$ts_lsp/node_modules/"; \
    tsls_bin="$(node -p 'const bin = require(process.argv[1]).bin; typeof bin === "string" ? bin : bin["typescript-language-server"]' "$ts_lsp/node_modules/typescript-language-server/package.json")"; \
    ln -s "../typescript-language-server/$tsls_bin" "$ts_lsp/node_modules/.bin/typescript-language-server"; \
    test "$(node -p 'require(process.argv[1]).version' "$ts_lsp/node_modules/typescript/package.json")" = "${TYPESCRIPT_VERSION}"; \
    test "$("$ts_lsp/node_modules/.bin/typescript-language-server" --version)" = "${TYPESCRIPT_LANGUAGE_SERVER_VERSION}"; \
    /opt/uv/tools/serena-agent/bin/python -c 'import os, sys; from solidlsp.language_servers.typescript_language_server import _get_install_dir, DEFAULT_TYPESCRIPT_VERSION, DEFAULT_TYPESCRIPT_LANGUAGE_SERVER_VERSION; lib = os.path.join(_get_install_dir(os.path.join(os.environ["SERENA_HOME"], "language_servers", "static", "TypeScriptLanguageServer"), DEFAULT_TYPESCRIPT_VERSION, DEFAULT_TYPESCRIPT_LANGUAGE_SERVER_VERSION), "node_modules", "typescript", "lib"); os.path.isdir(lib) or sys.exit("serena pins tsserver from " + lib + ", which is not a directory; re-check the TypeScript installation")'; \
    chown -R "${AGENT_UID}:${AGENT_GID}" "$SERENA_HOME"; \
    chmod -R a+rX "$SERENA_HOME"

# PASSWORDLESS SUDO, BECAUSE THE CONTAINER IS THE BOUNDARY AND NOTHING INSIDE
# IT IS.
#
# A worker that cannot install a package cannot finish a task whose toolchain
# this image does not already carry, and it does not fail usefully: it reasons
# about the work, narrates a plan, and spends an attempt (go-quicbaas#927). The
# isolation an operator asked for is the container — its own root filesystem,
# its own network policy, its own memory cgroup, and no credential the engine
# did not put there — so rationing privilege a second time inside it buys
# nothing and costs attempts.
#
# SUDO RATHER THAN `USER root`, and both consequences are the reason:
#
#   - FILE OWNERSHIP ON BIND MOUNTS. The spawn runs as the DAEMON's uid
#     (acp_backend.go, sandboxSpec) precisely so the files an agent writes are
#     owned by the daemon. A container running as root would leave root-owned
#     trees on any mount that is still a host bind — the persistent-tier
#     workspace — which the daemon can then neither clean up nor re-clone into.
#   - THE TOOL GRANT ITSELF. Claude Code refuses
#     --dangerously-skip-permissions when its uid is 0, so a root container
#     would have taken back the very grant that lets the agent run commands.
#
# So privilege is reachable, not ambient: the agent runs as an unprivileged uid
# whose /etc/passwd entry keeps ssh-keygen and therefore commit signing working,
# and escalates with `sudo` when it needs root.
#
# THE RULE NAMES ALL RATHER THAN ONE USER on purpose. AGENT_UID is a build
# argument — an operator building for a daemon on another uid passes another
# value — and a sudoers rule naming a user the image was not built for is a
# rule that silently does not apply. Inside a single-purpose sandbox whose only
# human-facing account IS the agent, "every user may become root" and "the
# agent may become root" are the same statement.
RUN set -eu; \
    printf '%s\n' 'ALL ALL=(ALL:ALL) NOPASSWD: ALL' > /etc/sudoers.d/agent-full-control; \
    chmod 0440 /etc/sudoers.d/agent-full-control; \
    visudo -cf /etc/sudoers.d/agent-full-control

USER ${AGENT_UID}:${AGENT_GID}
WORKDIR /workspace

# SERENA STARTS THE TYPESCRIPT SERVER FROM ITS OWN INSTALLATION, as the uid the
# spawn runs as, and reads a symbol through it; otherwise the build fails.
#
# The project stays untrusted, serena's default, so this run takes the tsserver
# pin path a session takes. It runs under a temporary HOME and SERENA_HOME
# whose language_servers links to the image's: a run against the real
# SERENA_HOME would leave a generated serena_config.yml, with its random
# auth_secret, in the image. Nothing may be downloaded into language_servers,
# and SERENA_HOME must hold nothing else afterwards.
RUN set -eux; \
    t="$(mktemp -d)"; \
    mkdir -p "$t/project" "$t/serena"; \
    printf '%s\n' '{"compilerOptions":{"strict":true},"include":["*.ts"]}' > "$t/project/tsconfig.json"; \
    printf '%s\n' 'export function greet(name: string): string {' '  return "Hello, " + name;' '}' > "$t/project/greeter.ts"; \
    ln -s "$SERENA_HOME/language_servers" "$t/serena/language_servers"; \
    touch "$t/marker"; \
    HOME="$t" SERENA_HOME="$t/serena" serena project create "$t/project" --language typescript > "$t/create.log" 2>&1 || { tail -n 40 "$t/create.log" >&2; exit 1; }; \
    HOME="$t" SERENA_HOME="$t/serena" timeout 300 serena project index-file "$t/project/greeter.ts" "$t/project" -v > "$t/index.log" 2>&1 || { tail -n 40 "$t/index.log" >&2; exit 1; }; \
    grep -qF -- '- greet at line' "$t/index.log" || { echo "serena did not read greet through its TypeScript installation:" >&2; tail -n 40 "$t/index.log" >&2; exit 1; }; \
    downloaded="$(find -L "$SERENA_HOME/language_servers" -type f -newer "$t/marker")"; \
    test -z "$downloaded" || { echo "serena wrote into its language servers instead of using the installed ones: $downloaded" >&2; exit 1; }; \
    rm -rf "$t"; \
    test "$(ls -A "$SERENA_HOME")" = "language_servers" || { echo "SERENA_HOME holds more than language_servers:" >&2; ls -A "$SERENA_HOME" >&2; exit 1; }

# THE SMOKE CHECK RUNS AS THE UID THE SPAWN WILL, and it fails the BUILD.
#
# The two binaries the checkout is made of are `git` and the `ssh` it execs,
# and a missing one of them is not visible until a job dies in a container an
# operator cannot see into. Running them here, after USER, is what makes "the
# image can check out over ssh" a property the build proves rather than a
# property the burn-in discovers. `ssh -V` prints to stderr and exits zero;
# what is asserted is that it resolves on PATH and runs under this uid at all.
#
# The verification toolchain is asserted the same way and for the same reason:
# a worker that cannot run `make lint` fails every review round on a clean
# tree. The last line is the one that matters most — it asserts the linter at
# the path the projects' Makefiles probe, `$(go env GOPATH)/bin`, not merely
# somewhere on the PATH, which is the difference between `make lint` running
# and `make lint` reporting the tool as missing.
#
# NO FORGE AND NO KEY IS TOUCHED. Nothing here reaches a forge, and the image
# carries no known_hosts: the forge's host key is pinned on the project's
# binding and mounted per attempt, never baked in. `govulncheck -version` is
# the one line that will consult the public Go vulnerability database if it can
# reach it; it prints its scanner version and exits 0 either way, so it neither
# leaks anything nor breaks an air-gapped build.
RUN set -eux; \
    git --version; \
    test "$(git config --system --get transfer.credentialsInUrl)" = die; \
    ssh -V; \
    golangci-lint --version; \
    gosec -version; \
    govulncheck -version; \
    test -x "$(go env GOPATH)/bin/golangci-lint"

# PRIVILEGE IS ASSERTED, NOT ASSUMED, and it is asserted as the uid the spawn
# runs as.
#
# Three separate things can break it and none of them is visible from a Docker
# build that merely installs the package: a missing sudoers drop-in, a sudo
# binary whose setuid bit did not survive the layer, and a uid the image has no
# /etc/passwd entry for — sudo resolves the invoking user through getpwuid and
# refuses outright ("you do not exist in the passwd database") without one.
#
# The install is proved END TO END rather than by `command -v sudo`, because
# "can escalate" and "can install" are different claims and the second is the
# one a worker needs. Debian's `hello` is added and purged again in the same
# layer, with the package lists it fetched, so the proof leaves the image exactly
# as it found it. The proof package must be one the image does not carry -- an
# install of a package already present proves nothing -- and nothing in the
# image depends on hello (probes.go's installProofPackage names the same package
# for the runtime probe).
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eux; \
    sudo -n true; \
    test "$(sudo -n id -u)" = "0"; \
    if sudo -n test -s /run/secrets/devcache_apt_proxy; then sudo -n sh -c '{ printf "Acquire::http::Proxy \""; cat /run/secrets/devcache_apt_proxy; printf "\";\n"; } > /etc/apt/apt.conf.d/99devcache-proxy'; fi; \
    sudo -n apt-get update -q; \
    sudo -n env DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends hello; \
    hello --version; \
    sudo -n apt-get purge -y -q --autoremove hello; \
    sudo -n rm -rf /var/lib/apt/lists/*; \
    sudo -n rm -f /etc/apt/apt.conf.d/99devcache-proxy; \
    test ! -e /usr/bin/hello

# JQ SURVIVES THE PROOF. The image carries jq (release scripts run in a worker
# need it), so it is asserted as this uid after the proof layer: a purge that
# ever removed more than it added fails the build instead of shipping an image
# without it.
RUN jq --version

# GCOVR SURVIVES THE PROOF. trusted-firmware's make test runs it
# (go-quicbaas#1829), so it is asserted after the proof layer like jq.
RUN gcovr --version

# FILE, CPIO AND WGET SURVIVE THE PROOF. go-trusted-platform's netboot and iso
# tests run them (go-quicbaas#3117), so they are asserted like gcovr.
RUN file --version
RUN cpio --version
RUN wget --version

# A SIGNED COMMIT SUCCEEDS AS THIS UID. This is the regression that would break
# publishing silently, so the build proves it.
#
# git signs with `gpg.format=ssh`, which means it execs ssh-keygen — and
# ssh-keygen calls getpwuid before it does anything else, exiting "No user
# exists for uid" when /etc/passwd has no entry for the uid it is running as.
# Nothing in the image resolves users but /etc/passwd, and the spawn clears
# the image's entrypoint, so no start-up script can add an entry later. The
# failure is not a warning: EVERY commit the publish step makes is signed, so an
# image that cannot sign is an image whose every task ends after the work is
# done and before it is pushed.
#
# THE KEY IS EPHEMERAL AND LOCAL. It is generated here, used here, verified
# here, and deleted in the same RUN, so no key material reaches a layer. No
# forge is contacted and no agent socket is involved — the real signing key
# lives in the KMS and arrives as a socket per attempt, never as a file — but
# the ssh-keygen path git takes is identical either way, which is what makes
# this a proof of the trap rather than of the key.
RUN set -eux; \
    export HOME=/tmp/signing-smoke; \
    mkdir -p "${HOME}"; \
    ssh-keygen -q -t ed25519 -N '' -C signing-smoke -f "${HOME}/key"; \
    printf '%s %s\n' 'signing-smoke@invalid' "$(cat "${HOME}/key.pub")" > "${HOME}/allowed_signers"; \
    git init -q "${HOME}/repo"; \
    git -C "${HOME}/repo" \
        -c user.name=signing-smoke -c user.email=signing-smoke@invalid \
        -c gpg.format=ssh -c user.signingkey="${HOME}/key" \
        commit -q --gpg-sign --allow-empty -m 'signing smoke'; \
    git -C "${HOME}/repo" cat-file commit HEAD | grep -q '^gpgsig'; \
    git -C "${HOME}/repo" \
        -c gpg.format=ssh -c gpg.ssh.allowedSignersFile="${HOME}/allowed_signers" \
        verify-commit HEAD; \
    rm -rf "${HOME}"

# THE SERENA LANGUAGES THIS IMAGE SERVES, written once: the languages label
# below reads this default, and the factory refuses an image without it. Each
# name is serena's language key, mapped here to the server serena runs for it
# (softwarefactoryworker.LanguageServers is the same vocabulary, and a test
# holds the two together). The build fails when a listed language's server is
# not on the PATH -- the npm servers' own prefix included -- so the label
# cannot claim a server the image does not carry.
ARG WORKER_LANGUAGES="go python typescript bash yaml markdown cpp rust ruby"
RUN set -eu; \
    PATH="${PATH}:/opt/serena/language-servers/bin"; \
    for language in ${WORKER_LANGUAGES}; do \
        case "$language" in \
            bash) server=bash-language-server ;; \
            cpp) server=clangd ;; \
            go) server=gopls ;; \
            markdown) server=marksman ;; \
            python) server=pyright-langserver ;; \
            ruby) server=ruby-lsp ;; \
            rust) server=rust-analyzer ;; \
            typescript) server=typescript-language-server ;; \
            yaml) server=yaml-language-server ;; \
            *) echo "WORKER_LANGUAGES names $language, which has no known language server" >&2; exit 1 ;; \
        esac; \
        command -v "$server" >/dev/null || \
            { echo "WORKER_LANGUAGES names $language, but its server $server is not on the PATH" >&2; exit 1; }; \
    done

CMD ["claude"]

# THE LABELS ARE THE IMAGE'S BILL OF MATERIALS, and four of them are read by
# software: io.quicbaas.worker.languages is how the factory knows which serena
# languages it may start (see WORKER_LANGUAGES above). io.quicbaas.worker.claude-code.version and ...codex.version are how
# the daemon's worker image refresh decides whether a bound image is behind the
# npm registry; ...gemini.version is how it refuses a rebuild that would move a
# bound image's Gemini CLI backwards (Gemini is not in the content tag, so it
# never makes an image stale by itself); every other one records what the image was built from, so an
# operator rolling back can see what they are rolling back to. The keys are
# declared once, in Go (softwarefactoryworker.Label*), and the refresh passes
# the same values as --label, so an image built here and one built by the
# daemon are labelled identically.
ARG GO_VERSION
ARG GOLANGCI_VERSION
ARG GOSEC_VERSION
ARG GOVULNCHECK_VERSION
ARG GOPLS_VERSION
ARG ACTIONLINT_VERSION
ARG OPENCODE_VERSION
ARG GH_VERSION
ARG GITLEAKS_VERSION
ARG PROTOC_VERSION
ARG PROTOC_GEN_GO_VERSION
ARG PROTOC_GEN_GO_GRPC_VERSION
ARG QUICBAAS_VERSION
LABEL org.opencontainers.image.title="QuicBaaS Software Factory Worker" \
      org.opencontainers.image.description="Worker container for the sdlc runner: claude-code, codex, gemini, opencode, gh, serena and its language servers, git, ssh, ssh-keygen, make, the Go toolchain, node, python, a JDK, protoc and the golangci-lint/gosec/govulncheck/actionlint/shellcheck verification tools" \
      org.opencontainers.image.vendor="QuicBaaS" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${QUICBAAS_VERSION}" \
      io.quicbaas.worker.base.version="${QUICBAAS_VERSION}" \
      io.quicbaas.worker.claude-code.version="${CLAUDE_CODE_VERSION}" \
      io.quicbaas.worker.codex.version="${CODEX_VERSION}" \
      io.quicbaas.worker.gemini.version="${GEMINI_CLI_VERSION}" \
      io.quicbaas.worker.languages="${WORKER_LANGUAGES}" \
      io.quicbaas.worker.hooks="protected-paths credentials format-lint tests-locked" \
      io.quicbaas.worker.go.version="${GO_VERSION}" \
      io.quicbaas.worker.golangci-lint.version="${GOLANGCI_VERSION}" \
      io.quicbaas.worker.gosec.version="${GOSEC_VERSION}" \
      io.quicbaas.worker.govulncheck.version="${GOVULNCHECK_VERSION}" \
      io.quicbaas.worker.gopls.version="${GOPLS_VERSION}" \
      io.quicbaas.worker.serena.version="${SERENA_VERSION}" \
      io.quicbaas.worker.actionlint.version="${ACTIONLINT_VERSION}" \
      io.quicbaas.worker.shellcheck.version="${SHELLCHECK_VERSION}" \
      io.quicbaas.worker.opencode.version="${OPENCODE_VERSION}" \
      io.quicbaas.worker.gh.version="${GH_VERSION}" \
      io.quicbaas.worker.gitleaks.version="${GITLEAKS_VERSION}" \
      io.quicbaas.worker.protoc.version="${PROTOC_VERSION}" \
      io.quicbaas.worker.protoc-gen-go.version="${PROTOC_GEN_GO_VERSION}" \
      io.quicbaas.worker.protoc-gen-go-grpc.version="${PROTOC_GEN_GO_GRPC_VERSION}" \
      io.quicbaas.worker.node.version="${NODE_VERSION}" \
      io.quicbaas.worker.uv.version="${UV_VERSION}" \
      io.quicbaas.worker.pyright.version="${PYRIGHT_VERSION}" \
      io.quicbaas.worker.typescript.version="${TYPESCRIPT_VERSION}" \
      io.quicbaas.worker.typescript-language-server.version="${TYPESCRIPT_LANGUAGE_SERVER_VERSION}" \
      io.quicbaas.worker.bash-language-server.version="${BASH_LANGUAGE_SERVER_VERSION}" \
      io.quicbaas.worker.yaml-language-server.version="${YAML_LANGUAGE_SERVER_VERSION}" \
      io.quicbaas.worker.ruby-lsp.version="${RUBY_LSP_VERSION}" \
      io.quicbaas.worker.clangd.version="${CLANGD_VERSION}" \
      io.quicbaas.worker.rust-analyzer.version="${RUST_ANALYZER_VERSION}" \
      io.quicbaas.worker.marksman.version="${MARKSMAN_VERSION}" \
      io.quicbaas.worker.openjdk.version="${OPENJDK_MAJOR}"
