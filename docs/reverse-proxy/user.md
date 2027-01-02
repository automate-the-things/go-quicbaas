# Reverse proxy: a certificate and a tenant for each host

> **Status: NORMATIVE** · Last verified: 2027-01-01

For a program that runs the engine through `sdk/go/reverseproxy`. No node runs it yet. What else a host supplies is in the [README](README.md).

## Supply the certificates

Give `Deps.Certificates` a source. The engine asks it at each handshake for the certificate of the server name the client sent:

```go
// hostCertificates maps a host to its certificate chain and its signer.
type hostCertificates map[string]*tls.Certificate

func (h hostCertificates) Certificate(_ context.Context, name string) (*tls.Certificate, error) {
	cert, ok := h[name]
	if !ok {
		return nil, fmt.Errorf("no certificate for %q", name)
	}
	return cert, nil
}

signer, err := quicbaas.NewQuicBaaSSigner(client, keyID)
if err != nil {
	return err
}
engine, err := reverseproxy.New(cfg, reverseproxy.Deps{
	Certificates: hostCertificates{
		"shop.example.com": {Certificate: chain, PrivateKey: signer},
	},
})
```

- `PrivateKey` is any `crypto.Signer`. With `QuicBaaSSigner` the private key stays in the key service and the proxy only asks it to sign. That signer takes an RSA or ECDSA key.
- The name the source gets is lower case and has no final dot.
- The engine sets no deadline on the source or the signer. Bound the calls they make.
- `ServerTLS` may be left out. Set it for client authentication, which stays in force. `New` refuses one that carries `Certificates`, `GetCertificate` or `GetConfigForClient` beside a source (`ErrServerTLSChoosesCertificate`).

## Which handshakes are refused

The engine falls back to no other certificate. It logs the refusal as a `CertificateError` with the server name.

| Handshake | Error |
|---|---|
| The client sends no server name, as for an IP address | `ErrServerNameRequired` |
| No current route serves the name. A route without a host serves every name | `ErrServerNameNotServed`; the source is not asked |
| The source returns an error | That error |
| The source returns no certificate, or an empty chain | `ErrNoCertificate` |
| The certificate's private key cannot sign | `ErrCertificateNoSigner` |
| The client does not offer TLS 1.3, with or without a source | The TLS library's own error |

With a source, a request must be for the host its handshake named; case, a port and a final dot make no difference. A request for another host on the same connection, or without a host, is answered `421 Misdirected Request` before a route is matched, and the audit sink records the denial. An HTTP/2 client that reuses a connection for a second host can open a new one on this answer. Without a source, all hosts share one TLS configuration and nothing is compared.

## Give a route to a tenant

Name the tenant on the route and on its pool, and list the addresses that may call it:

```yaml
routes:
  - id: shop
    hosts: [shop.example.com]
    path-prefix: /
    pool: shop
    tenant: tenant-a
    client-ranges: [192.0.2.0/24, "2001:db8::/32"]
    auth: {mode: public}
pools:
  - id: shop
    tenant: tenant-a
    backends: [{url: "http://10.0.0.5:8080"}]
```

Such a configuration needs three things in `Deps`:

```go
reverseproxy.Deps{
	Certificates: certificates,
	// tenantNetworks is yours. Two tenants may use the same address.
	Dial: func(ctx context.Context, tenant, network, address string) (net.Conn, error) {
		return tenantNetworks.Dial(ctx, tenant, network, address)
	},
	Meter: meter, // Listener and Conn
}
```

- `Dial` opens every connection to a backend. The tenant it gets is empty for a pool without one. Return an error for a tenant you do not know; the engine dials no other way.
- `Meter.Conn` gets each connection whose handshake named a host of the tenant. Its bytes count from the client hello on. If the engine had to ask the client for a second hello, that one request is not counted.
- A listener may name a tenant too. `Meter.Listener` then counts all of it, and `Meter.Conn` is not asked. It serves the routes of its tenant and the routes of none.
- A host belongs to one tenant, and a route without a host never serves it.

`New` and `Reload` refuse:

| Configuration | Error |
|---|---|
| A tenant that is blank or has spaces around it | `ErrTenantInvalid`, on a listener `ErrListenerTenantInvalid` |
| A route and a pool with different tenants, or only one of them with a tenant | `ErrTenantMismatch` |
| A route with a tenant that lists no host, or `*` | `ErrTenantHostRequired` |
| Two routes that share a host and name different tenants, or of which only one names a tenant | `ErrHostOfTwoTenants` |
| A client range that is not a prefix such as `192.0.2.0/24` | `ErrInvalidClientRange` |
| `client-ranges: []` on a route without a tenant | `ErrClientRangesEmpty` |
| A tenant without `Meter`, `Certificates` or `Dial` | `ErrMeterRequired`, `ErrTenantCertificatesRequired`, `ErrDialRequired` |

What a client then sees:

| Request | Answer |
|---|---|
| From an address outside the ranges. A route with a tenant and no `client-ranges` admits nobody; one without a tenant is then open to all | `403 Forbidden`, before the caller is checked |
| For a route of another tenant than the connection's, as after a `Reload` that moved the host | `421 Misdirected Request`, and the connection closes. A new one reaches the route |
| To a host whose connection the meter refused | The handshake fails. The log has `ErrMeterRefusedConn` or `ErrMeterNoConn` |

The audit sink records each 403 and 421 as a denial. The address checked is the one the connection comes from, not one in a header. So behind another proxy the ranges see that proxy. A request that already runs when a `Reload` moves its host goes on to its end, as does an upgraded connection.

## Change certificates while the engine runs

| To | Do |
|---|---|
| Add or remove a host | `Reload` with the new routes. The next handshake sees them |
| Replace certificates | `SetCertificates` with a new source, or let the source return the new certificate. `SetCertificates` refuses nil, and an engine built without a source |
| Stop a host | Disable its key. New connections to the host fail and other hosts still answer |

None of these closes an open connection: it lives on until the client or the server closes it. Session tickets are off when a source is set, because a resumed session needs no signature and would go on after the key is disabled. So each new connection makes a full handshake.

## What a signature costs

The signer is asked once for each full handshake. `BenchmarkHandshake_KeyServiceSigner` measures it:

| Measured | Median of 5 runs |
|---|---|
| A full handshake, client and server together | 3.07 ms |
| The signature in it | 0.13 ms |
| Signatures for each handshake | 1 |

This was measured on 2027-01-01 with Go 1.27.5, 8 threads of an Intel Xeon Gold 6258R at 2.70 GHz, over loopback, one handshake after the other, 3 seconds a run. Other work kept the machine busy, so an idle one may be faster. The key is ECDSA P-256 and the signer signs in the same process. **The figures leave out the call to a key service**: its round trip comes on top, once for each handshake, and was not measured. To measure on your machine:

```sh
go test -tags 'local rest' -run '^$' -bench Handshake_KeyServiceSigner -benchtime 3s -count 5 ./pkg/reverseproxy
```
