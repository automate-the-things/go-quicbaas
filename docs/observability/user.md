# Observability — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How to see what a running server is doing.

## Prerequisites

- A running server you can reach. The examples use its REST port, 8443 by
  default.
- For metrics, a Prometheus-compatible scraper and an access token.
- Nothing more for health: the probes need no login.

## First run: wire the probes

```bash
# Liveness: restart the process when this fails.
curl -fsS https://quicbaas.example.com:8443/api/v1/health/live

# Readiness: stop sending traffic when this fails.
curl -fsS https://quicbaas.example.com:8443/api/v1/health/ready
```

Point your supervisor at liveness and your load balancer at readiness. A node
that waits for its cluster is alive and not ready; a supervisor that watches
readiness would restart it again and again.

## Common tasks

### Find out why a node does not serve

```bash
curl -sS https://quicbaas.example.com:8443/api/v1/health/ready
quicbaas cluster status
quicbaas barrier status
```

The readiness answer has the reason in `checks.service.message`. It does not
say whether the server is sealed; `barrier status` does.

### Scrape metrics

```yaml
scrape_configs:
  - job_name: quicbaas
    scheme: https
    metrics_path: /api/v1/metrics/
    authorization:
      credentials_file: /etc/prometheus/quicbaas-token
    static_configs:
      - targets: ["quicbaas.example.com:8443"]
```

The route refuses a caller without a valid token. Replace the token in the
file before it expires.

The scrape files in `deployments/prometheus`, `prometheus.yml` and
`prometheus-standalone.yml`, do not match the server. They use port 8080 and
the path `/v1/metrics/`, and they send no token. Start from the example above.

The alert rules in `deployments/prometheus/alerts.yml` match the server. They
name only metrics that the server has. See [engineering.md](engineering.md)
for the list of metrics.

### Get more detail from one command

```bash
quicbaas --log-level debug cluster status
```

### Write server logs to a file

```bash
quicbaasd start --log-file /var/log/quicbaas/quicbaasd.log
tail -f /var/log/quicbaas/quicbaasd.log
```

The server appends to the file and never rotates it.

### Check one subsystem

Vector search, Ollama, the orchestrator, the key service and each object
backend have their own health route. These need a token and a permission; see
[api.md](api.md).

```bash
curl -fsS -H "Authorization: Bearer $TOKEN" \
  https://quicbaas.example.com:8443/api/v1/vector/health
```

## Before you expose the server

Health is public on the same port as the API and cannot be bound to another
address. If outsiders must not see it, block `/api/v1/health` in your proxy.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Restart loop while the cluster forms | The supervisor watches readiness instead of liveness. |
| Ready, but requests fail | The server may be sealed; readiness does not show it. Check `barrier status`. |
| The probes get no answer from another host while the server is sealed | A server that starts sealed listens on `server.sealed_bind_host`, by default `127.0.0.1`. |
| The metrics scrape answers 401 | No token, or an expired one. |
| A metric is missing | Its component has not been used since the start, or the server does not serve it. |
| The performance summary shows zeros | It always does. Use `/api/v1/metrics/`. |
| The server refuses to start after you set `logging.output: file` | The server takes the path only from `--log-file`. Use the flag. |
| No traces | The server exports none. The command line tool sets up an exporter only when built with the `otel` tag, and a command that calls a server creates no span. |

## What to use instead

- For a security record: [audit logging](../audit-logging/).
- For stored time series: [time series](../timeseries/).
- For alerts: the tool that scrapes the metrics.
