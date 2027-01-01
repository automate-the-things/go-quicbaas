# Reverse proxy: a certificate for each host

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
