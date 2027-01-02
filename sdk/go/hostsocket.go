// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package quicbaas

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
)

// The environment a unit's host socket client reads (plugin-kit, #3571). The
// node agent sets them when it starts a unit or a plugin: the path of the
// unit's host socket and the unit's identity files (its certificate, its key
// and the trust bundle the host socket's certificate chains to).
const (
	// HostSocketEnv names the path of the unit's host socket.
	HostSocketEnv = "QUICBAAS_HOST_SOCKET"
	// IdentityCertEnv names the PEM file holding the unit's certificate
	// chain, leaf first.
	IdentityCertEnv = "QUICBAAS_IDENTITY_CERT"
	// IdentityKeyEnv names the PEM file holding the unit's private key.
	IdentityKeyEnv = "QUICBAAS_IDENTITY_KEY"
	// IdentityCAEnv names the PEM trust bundle the host socket's server
	// certificate is verified against.
	IdentityCAEnv = "QUICBAAS_IDENTITY_CA"
	// HostServerNameEnv optionally names the server name the host socket's
	// certificate is verified for. When unset, gRPC's authority for a Unix
	// target is used ("localhost").
	HostServerNameEnv = "QUICBAAS_HOST_SERVER_NAME"
)

// HostEnvError is the error WithHostSocket returns when a variable of the
// unit's environment is unset or names a file it cannot use. Variable is the
// variable's name; Path is its value, empty when the variable is unset.
type HostEnvError struct {
	Variable string
	Path     string
	Err      error
}

func (e *HostEnvError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("host socket: %s is not set", e.Variable)
	}
	return fmt.Sprintf("host socket: %s=%s: %v", e.Variable, e.Path, e.Err)
}

func (e *HostEnvError) Unwrap() error { return e.Err }

// WithHostSocket configures the client for the unit's host socket from the
// unit's environment: the Unix transport to $QUICBAAS_HOST_SOCKET with
// mutual TLS, presenting the certificate and key in $QUICBAAS_IDENTITY_CERT
// and $QUICBAAS_IDENTITY_KEY and verifying the host against the bundle in
// $QUICBAAS_IDENTITY_CA. The quicbaas transport and the go-qrdb sub-client
// both dial the socket with it.
//
// The identity files are read again on every TLS handshake, so a
// certificate the node agent renews in place is presented on the next
// connection without rebuilding the client. The trust bundle is read once.
//
// An unset variable, a missing or unreadable file, a socket path that is not
// a socket, a certificate that does not match its key or a bundle with no
// certificate is a *HostEnvError naming the variable. WithHostSocket replaces
// any WithUnix or WithTLS given before it.
//
//	client, err := quicbaas.NewClient("host", quicbaas.WithHostSocket())
func WithHostSocket() Option {
	return func(o *clientOptions) error {
		socket, cfg, err := hostSocketConfig(os.LookupEnv)
		if err != nil {
			return err
		}
		o.transportType = TransportUnix
		o.unixSocketPath = socket
		o.tlsEnabled = true
		o.tlsConfig = cfg
		return nil
	}
}

// hostSocketConfig reads the host socket environment through lookup and
// returns the socket path and the mutual TLS config.
func hostSocketConfig(lookup func(string) (string, bool)) (string, *tls.Config, error) {
	get := func(name string) (string, error) {
		v, ok := lookup(name)
		if !ok || v == "" {
			return "", &HostEnvError{Variable: name}
		}
		return v, nil
	}
	socket, err := get(HostSocketEnv)
	if err != nil {
		return "", nil, err
	}
	fi, err := os.Stat(socket)
	if err != nil {
		return "", nil, &HostEnvError{Variable: HostSocketEnv, Path: socket, Err: err}
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return "", nil, &HostEnvError{Variable: HostSocketEnv, Path: socket, Err: errors.New("not a Unix socket")}
	}
	certFile, err := get(IdentityCertEnv)
	if err != nil {
		return "", nil, err
	}
	keyFile, err := get(IdentityKeyEnv)
	if err != nil {
		return "", nil, err
	}
	caFile, err := get(IdentityCAEnv)
	if err != nil {
		return "", nil, err
	}
	// Load the pair now so a missing or mismatched identity is refused
	// when the client is built, not at its first call.
	if _, err := loadIdentityPair(certFile, keyFile); err != nil {
		return "", nil, err
	}
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		return "", nil, &HostEnvError{Variable: IdentityCAEnv, Path: caFile, Err: err}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return "", nil, &HostEnvError{Variable: IdentityCAEnv, Path: caFile, Err: errors.New("no PEM certificate in the trust bundle")}
	}
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    pool,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return loadIdentityPair(certFile, keyFile)
		},
	}
	if name, ok := lookup(HostServerNameEnv); ok && name != "" {
		cfg.ServerName = name
	}
	return socket, cfg, nil
}

// loadIdentityPair reads the unit's certificate and key, naming the
// variable of the file that fails.
func loadIdentityPair(certFile, keyFile string) (*tls.Certificate, error) {
	if _, err := os.Stat(certFile); err != nil {
		return nil, &HostEnvError{Variable: IdentityCertEnv, Path: certFile, Err: err}
	}
	if _, err := os.Stat(keyFile); err != nil {
		return nil, &HostEnvError{Variable: IdentityKeyEnv, Path: keyFile, Err: err}
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, &HostEnvError{Variable: IdentityCertEnv, Path: certFile, Err: fmt.Errorf("load the certificate with the key %s: %w", keyFile, err)}
	}
	return &pair, nil
}
