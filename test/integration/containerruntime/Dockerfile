# Container runtime integration test runner.
# libseccomp-dev and the seccomp tag give runc the seccomp support unprivileged containers need.
# apparmor provides apparmor_parser, which loads the AppArmor tests' profile on a host with AppArmor.

FROM golang:1.27.5

# The apt cache, when the build passes it as the devcache_apt_proxy secret (go-quicbaas#3162).
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eu; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends apparmor busybox-static libseccomp-dev pkg-config; \
    rm -rf /var/lib/apt/lists/*; \
    rm -f /etc/apt/apt.conf.d/99devcache-proxy

WORKDIR /workspace/go-quicbaas

COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/

# Module credentials arrive as a BuildKit secret, sourced for this run only, as in test/integration/Dockerfile.
RUN --mount=type=secret,id=gomodauth \
    set -eu; \
    if [ -f /run/secrets/gomodauth ]; then set -a; . /run/secrets/gomodauth; set +a; fi; \
    go mod download

COPY . .

RUN CGO_ENABLED=1 go test -c -race -buildvcs=false \
    -tags 'integration containers_image_openpgp exclude_graphdriver_btrfs seccomp' \
    -o /usr/local/bin/containerruntime.test ./test/integration/containerruntime
# The internal/containerruntime layer-store tests need root, so they run here too.
RUN CGO_ENABLED=1 go test -c -race -buildvcs=false \
    -tags 'integration containers_image_openpgp exclude_graphdriver_btrfs seccomp' \
    -o /usr/local/bin/containerruntime-internal.test ./internal/containerruntime

ENV CONTAINERRUNTIME_BUSYBOX=/bin/busybox

# On cgroup v2 a cgroup that holds processes cannot enable domain controllers
# for its children, so the shell moves itself, and the tests it starts, out of
# the root in which libcontainer creates the containers' cgroups.
CMD ["sh", "-c", "set -e; if [ -f /sys/fs/cgroup/cgroup.controllers ]; then mkdir -p /sys/fs/cgroup/runner; echo $$ > /sys/fs/cgroup/runner/cgroup.procs; fi; /usr/local/bin/containerruntime.test -test.v -test.count=1 -test.timeout=10m; /usr/local/bin/containerruntime-internal.test -test.v -test.count=1 -test.timeout=10m -test.run '^(TestStorageLayerCommitter|TestBuildImage)_'"]
