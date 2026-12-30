# Process unit integration test runner. The test binary is static: it is the
# program of the units it starts, which see no shared library.

FROM golang:1.27.5

WORKDIR /workspace/go-quicbaas

COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/

# Module credentials arrive as a BuildKit secret, sourced for this run only, as in test/integration/Dockerfile.
RUN --mount=type=secret,id=gomodauth \
    set -eu; \
    if [ -f /run/secrets/gomodauth ]; then set -a; . /run/secrets/gomodauth; set +a; fi; \
    go mod download

COPY . .

RUN CGO_ENABLED=0 go test -c -buildvcs=false -tags integration \
    -o /usr/local/bin/unit.test ./test/integration/unit

# Without it the tests skip; with it a test that lacks a right fails.
ENV UNIT_SUITE_PRIVILEGED=1

CMD ["/usr/local/bin/unit.test", "-test.v", "-test.count=1", "-test.timeout=10m"]
