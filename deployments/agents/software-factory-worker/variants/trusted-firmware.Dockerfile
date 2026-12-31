# trusted-firmware lane image: the published worker plus cppcheck, trivy and the OP-TEE QEMU build's host tools; trivy's pins match pkg/version/toolchain.mk (variants_test.go).
ARG BASE=ghcr.io/jeremyhahn/quicbaas-software-factory-worker:current
FROM ${BASE} AS trivy
USER root
ARG TRIVY_VERSION=v0.77.0
ARG GO_TOOL_DEPENDENCY_FLOORS="github.com/go-jose/go-jose/v4@v4.1.9 github.com/klauspost/compress@v1.21.0 golang.org/x/crypto@v0.62.0 golang.org/x/mod@v0.44.0 golang.org/x/net@v0.65.0 golang.org/x/text@v0.45.0 golang.org/x/tools@v0.54.0 google.golang.org/grpc@v1.86.0"
RUN set -eu; \
    export PATH="/usr/local/go/bin:$PATH" CGO_ENABLED=0 GOFLAGS=; \
    tmp="$(mktemp -d)"; \
    export GOMODCACHE="$tmp/mod" GOCACHE="$tmp/cache"; \
    mkdir "$tmp/work"; cd "$tmp/work"; \
    go mod init build.local/trivy; \
    go get "github.com/aquasecurity/trivy/cmd/trivy@${TRIVY_VERSION}"; \
    set -- ${GO_TOOL_DEPENDENCY_FLOORS}; \
    floors=""; \
    for floor do \
      if go list -m "${floor%@*}" >/dev/null 2>&1; then floors="$floors $floor"; fi; \
    done; \
    if [ -n "$floors" ]; then go get $floors; fi; \
    go get "github.com/aquasecurity/trivy/cmd/trivy@${TRIVY_VERSION}"; \
    go build -ldflags "-s -w -X github.com/aquasecurity/trivy/pkg/version/app.ver=${TRIVY_VERSION#v}" -o /out/trivy github.com/aquasecurity/trivy/cmd/trivy; \
    cd /; go clean -modcache; rm -rf "$tmp"; \
    case "$(/out/trivy --version)" in *"Version: ${TRIVY_VERSION#v}"*) ;; *) echo "trivy does not match ${TRIVY_VERSION}" >&2; exit 1 ;; esac
FROM ${BASE}
USER root
RUN apt-get -o Acquire::ForceIPv4=true update \
 && DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::ForceIPv4=true upgrade -y \
 && DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::ForceIPv4=true install -y --no-install-recommends cppcheck ca-certificates curl \
      file libgnutls28-dev python3-pip python3-setuptools \
      bc bison cpio device-tree-compiler flex libslirp-dev ninja-build \
      python3-cryptography python3-pyelftools python3-venv wget \
 && for floor in \
      libkrb5-3=1.21.3-5+deb13u2 libgssapi-krb5-2=1.21.3-5+deb13u2 libk5crypto3=1.21.3-5+deb13u2 \
      libkrb5support0=1.21.3-5+deb13u2 libgssrpc4t64=1.21.3-5+deb13u2 libkadm5clnt-mit12=1.21.3-5+deb13u2 \
      libkadm5srv-mit12=1.21.3-5+deb13u2 libkdb5-10t64=1.21.3-5+deb13u2 libkrb5-dev=1.21.3-5+deb13u2 \
      krb5-multidev=1.21.3-5+deb13u2 linux-libc-dev=6.12.118-1 \
      libwebkit2gtk-4.1-0=2.54.3-1~deb13u1 libjavascriptcoregtk-4.1-0=2.54.3-1~deb13u1 \
      libwebkit2gtk-4.1-dev=2.54.3-1~deb13u1 libjavascriptcoregtk-4.1-dev=2.54.3-1~deb13u1 \
      gir1.2-webkit2-4.1=2.54.3-1~deb13u1 gir1.2-javascriptcoregtk-4.1=2.54.3-1~deb13u1; do \
      pkg="${floor%%=*}"; min="${floor#*=}"; \
      v="$(dpkg-query -W -f='${Version}' "$pkg" 2>/dev/null || true)"; \
      [ -n "$v" ] || continue; \
      dpkg --compare-versions "$v" ge "$min" || { echo "$pkg $v is below its fixed version $min" >&2; exit 1; }; \
    done \
 && rm -rf /var/lib/apt/lists/* \
 && cppcheck --version && test -x /usr/bin/file \
 && python3 -c 'import ensurepip, cryptography, elftools' \
 && dtc --version && ninja --version
COPY --from=trivy /out/trivy /usr/local/bin/trivy
RUN trivy --version
USER 1000:1000
LABEL io.quicbaas.worker.project="trusted-firmware"
