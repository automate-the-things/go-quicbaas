# Signal Bridge Integration Tests

A Docker Compose stack for quicbaasd and signalbridge, and a smoke test.

## Test Structure

- `docker-compose.yml` - The services `quicbaasd` and `signalbridge`. There is
  no go-signal service.
- `smoke_test.go` - Connectivity and bot command test

The compose file builds `quicbaasd` from `test/Dockerfile` and `signalbridge`
from `Dockerfile.signalbridge` in this directory. Neither file is in the
repository, so the images do not build and the stack does not start.

## Running Tests

```bash
make integration-test-signalbridge
```

This target:
1. Runs `docker compose up -d`; it goes on when that fails
2. Waits up to 30 seconds for a service to be healthy, then goes on
3. Runs the smoke test on the host
4. Tears down the stack

## Smoke Test Coverage

- `TestSignalBridgeSmoke` - The bridge's health check, the bot's `help` command
  and the connection to quicbaasd. A failed `help` command is logged and does
  not fail the test.
- `TestSignalBridgeQuicBaaSIntegration` - The health check of quicbaasd

The first test skips when `signalbridge-bridge:8000` cannot be reached, the
second when `quicbaasd:9090` cannot. The target succeeds with both skipped.
