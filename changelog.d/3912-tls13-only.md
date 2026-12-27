### Removed

- The registry's `tls.min_version` setting is gone (#3912).

### Fixed

- The fleet node's clients, the deploy preflight and the signal bridge accept
  TLS 1.3 only (#3912). They accepted TLS 1.2.
- A fleet node's event stream does not start, and the signal bridge does not
  connect, when a configured certificate, key or CA file cannot be used
  (#3912). The event stream went on without its client certificate.
- `signalbridge serve` and `signalbridge register` accept only an `https://`
  go-signal URL and `serve` refuses an `http://` `quicbaasAddr` (#3912).
- The signal bridge uses `quicbaasCA`, `quicbaasCert`, `quicbaasKey` and
  `quicbaasTransport` for its connection to QuicBaaS (#3912). It sent the
  certificate to the go-signal server instead. The go-signal server is
  verified against the system roots.
- A fleet node whose control plane does not speak TLS 1.3 stops with an error
  that names it (#3912). It retried until shutdown.
- The HTTP clients for model providers, identity providers, forges, registries
  and Slack, `txn execute`, the REST client and the SDK's REST, MCP, gRPC,
  image and platform token clients accept TLS 1.3 only (#3912). They accepted
  TLS 1.2 by default. An HTTP client's error names the server that was refused.
