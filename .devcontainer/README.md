# QuicBaaS Development Container

This devcontainer provides a complete development environment for QuicBaaS with all services pre-configured and running.

## Features

- Go 1.27.5 development environment
- All Go development tools (golangci-lint, delve, gopls, etc.); golangci-lint,
  protoc-gen-go and protoc-gen-go-grpc at the pins in `pkg/version/toolchain.mk`.
  The image's protoc is Alpine's; run `make install-proto-tools` for the pinned
  one before `make proto-gen`
- Docker-in-Docker support for integration tests
- A script that starts the QuicBaaS server (see [Automatically Started Services](#automatically-started-services))
- Port forwarding for all services

## Automatically Started Services

When the devcontainer starts, `start-quicbaas.sh` builds the server and starts it.
The first start needs a SPIFFE trust domain, which the script's configuration
does not set. Without it the server stops, and the log names
`iam.spiffe_trust_domain`. Add the key to the `iam:` section in the script and
run the script again:

```yaml
iam:
  spiffe_trust_domain: "quicbaas.example.test"
```

TLS is always on. `tls_enabled: false` in the script has no effect: the server
issues its own certificate at the first start. The script's own health check
uses an `http` address and does not reach the REST API; it then waits for the
Unix socket.

The running server listens here:

| Service | Port/Path | Description |
|---------|-----------|-------------|
| REST API | https://localhost:8443 | REST over HTTPS |
| gRPC TCP | localhost:9090 | gRPC over TLS |
| HTTP/3 | localhost:8443 (UDP) | REST over HTTP/3 |
| MCP | https://localhost:11443 | Model Context Protocol |
| Unix Socket | /tmp/quicbaas.sock | Unix domain socket |
| Raft | localhost:63000 | Raft consensus |

## Quick Start

1. Open this repository in VS Code
2. Click "Reopen in Container" when prompted
3. Wait for the container to build and start
4. Set the trust domain and run `start-quicbaas.sh`

## Testing the Server

```bash
# Health check (-k: the server's own CA issued the certificate)
curl -k https://localhost:8443/health

# View server logs
tail -f /var/log/quicbaas/server.log

# Check server status
cat /tmp/quicbaas.pid
```

## Server Management

### Check Server Status
```bash
# Check if running
if [ -f /tmp/quicbaas.pid ]; then
    PID=$(cat /tmp/quicbaas.pid)
    if kill -0 $PID 2>/dev/null; then
        echo "QuicBaaS is running (PID: $PID)"
    else
        echo "QuicBaaS is not running"
    fi
fi
```

### Stop Server
```bash
/tmp/stop-quicbaas.sh
```

### Restart Server
```bash
# Stop the server
/tmp/stop-quicbaas.sh

# Start it again
/workspace/.devcontainer/start-quicbaas.sh
```

### View Logs
```bash
# Real-time logs
tail -f /var/log/quicbaas/server.log

# Last 100 lines
tail -n 100 /var/log/quicbaas/server.log

# Search logs
grep -i error /var/log/quicbaas/server.log
```

## Development Workflow

### Building
```bash
# Build all binaries
make build

# Build specific components
go build ./cmd/quicbaasd
go build ./cmd/quicbaas
```

### Testing
```bash
# Run unit tests
make test

# Run integration tests
make integration-test

# Run specific package tests
go test -v ./pkg/api/rest/...

# Run benchmarks
make benchmark
```

### Code Quality
```bash
# Format code
make fmt

# Run linters
make lint

# Run security scan
make security-scan
```

## Environment Variables

The devcontainer sets the following environment variables:

```bash
QUICBAAS_LOG_LEVEL=debug
QUICBAAS_LOG_FORMAT=console
QUICBAAS_DATA_DIR=/data
QUICBAAS_SERVER_ENABLE_REST=true
QUICBAAS_SERVER_ENABLE_TCP=true
QUICBAAS_SERVER_ENABLE_QUIC=true
QUICBAAS_SERVER_PORT=8080
QUICBAAS_SERVER_GRPC_PORT=9090
QUICBAAS_SERVER_QUIC_PORT=4433
QUICBAAS_SERVER_UNIX_SOCKET=/tmp/quicbaas.sock
```

## Data Persistence

Data is persisted in Docker volumes:

- `quicbaas-data`: Server data directory
- `quicbaas-gomod-cache`: Go module cache
- `quicbaas-gobuild-cache`: Go build cache

To reset data:
```bash
docker volume rm quicbaas-data
```

## Configuration

The server uses a development configuration file generated at `/tmp/quicbaas-dev.yaml`.

Key features enabled:
- All protocols (REST, gRPC, QUIC, Unix socket)
- KMS with software backend
- Secrets management
- IAM with local authentication
- Debug logging
- Fast development settings (reduced sync, smaller buffers)

## Troubleshooting

### Server won't start

Check the logs:
```bash
tail -n 100 /var/log/quicbaas/server.log
```

### Port already in use

Stop any conflicting processes:
```bash
sudo lsof -i :8443
sudo lsof -i :9090
sudo lsof -i :11443
```

### Container rebuild

If you encounter issues, rebuild the container:
```bash
# From VS Code Command Palette
Dev Containers: Rebuild Container
```

### Reset everything

```bash
docker volume rm quicbaas-data quicbaas-gomod-cache quicbaas-gobuild-cache
```

## VS Code Integration

### Recommended Extensions

These extensions are installed automatically:
- Go (official)
- Docker
- Code Spell Checker
- GitLens
- Markdown All in One
- YAML
- Protocol Buffers
- Error Lens
- Todo Tree

### Debugging

The repository has no launch configuration. The image has `dlv`, and port 2345
is forwarded for remote debugging.

## Performance

The devcontainer is configured with:
- 8GB memory minimum
- 4 CPU cores minimum
- Docker-in-Docker for isolation
- Volume caching for fast builds

## Security

Development mode has security features disabled for convenience:
- No encryption at rest
- No FIPS mode
- Local authentication only

For production configuration, see `.quicbaas.example.yaml` in the repository root.

## Additional Resources

- [QuicBaaS Documentation](../docs/)
- [Cache Documentation](../docs/cache/)
- [Security Documentation](../docs/security-hardening/)
- [KMS Documentation](../docs/kms/)
- [IAM Documentation](../docs/iam/)
