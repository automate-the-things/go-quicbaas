# Unit supervision integration test runner.
# libseccomp-dev and the seccomp tag let the process launcher install a unit's seccomp profile.

FROM golang:1.27.5

# The apt cache, when the build passes it as the devcache_apt_proxy secret (go-quicbaas#3162).
RUN --mount=type=secret,id=devcache_apt_proxy \
    set -eu; \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends libseccomp-dev pkg-config; \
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

RUN CGO_ENABLED=1 go test -c -race -buildvcs=false -tags 'integration seccomp' \
    -o /usr/local/bin/unit.test ./test/integration/unit
# The launcher's own tests run here too: an ordinary build has no seccomp
# support, so TestExecLauncher_SeccompProfileIsApplied skips everywhere else.
RUN CGO_ENABLED=1 go test -c -race -buildvcs=false -tags seccomp \
    -o /usr/local/bin/unit-launcher.test ./pkg/fleet/unit

# On cgroup v2 a cgroup that holds processes cannot enable controllers for its
# children, so the shell moves itself, and the tests it starts, out of the
# root under which the tests create the units' leaves.
CMD ["sh", "-c", "set -e; mkdir -p /sys/fs/cgroup/runner; echo $$ > /sys/fs/cgroup/runner/cgroup.procs; echo '+memory +cpu' > /sys/fs/cgroup/cgroup.subtree_control; /usr/local/bin/unit.test -test.v -test.count=1 -test.timeout=10m; /usr/local/bin/unit-launcher.test -test.v -test.count=1 -test.timeout=5m -test.run '^TestExecLauncher_'"]
