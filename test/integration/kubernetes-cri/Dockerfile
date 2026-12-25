# Kubernetes CRI endpoint integration test runner.
# libseccomp-dev and the seccomp tag give runc the seccomp support unprivileged containers need.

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

# The agent as an operator builds it for a kubelet, and one without the kubernetes tag.
RUN CGO_ENABLED=1 go build -buildvcs=false \
    -tags 'kubernetes containers_image_openpgp exclude_graphdriver_btrfs seccomp' \
    -o /usr/local/bin/quicbaas-cri ./cmd/quicbaas
RUN CGO_ENABLED=1 go build -buildvcs=false \
    -tags 'containers_image_openpgp exclude_graphdriver_btrfs seccomp' \
    -o /usr/local/bin/quicbaas-plain ./cmd/quicbaas
RUN CGO_ENABLED=1 go test -c -buildvcs=false -tags integration \
    -o /usr/local/bin/kubernetes-cri.test ./test/integration/kubernetes-cri

ENV KUBERNETES_CRI_AGENT=/usr/local/bin/quicbaas-cri \
    KUBERNETES_CRI_PLAIN_AGENT=/usr/local/bin/quicbaas-plain

CMD ["/usr/local/bin/kubernetes-cri.test", "-test.v", "-test.count=1", "-test.timeout=10m"]
