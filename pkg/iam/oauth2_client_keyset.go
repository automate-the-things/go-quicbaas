// Copyright (c) 2025 Automate The Things, LLC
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

package iam

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jeremyhahn/go-xkms/pkg/netguard"
)

const (
	// clientKeySetTTL is how long a set read from a jwks_uri is used, and so
	// how long a certificate its client took out of it is still accepted.
	clientKeySetTTL = time.Minute
	// clientKeySetRetryAfter is the least time between two reads of one
	// address. Anyone can present a certificate that is not in the set.
	clientKeySetRetryAfter = 5 * time.Second
	// clientKeySetReadTimeout bounds one read, from the name lookup to the
	// last byte of the answer.
	clientKeySetReadTimeout = 5 * time.Second
	// clientKeySetMaxIdleConns caps the connections kept to clients' servers.
	clientKeySetMaxIdleConns = 16
)

// clientKeySets reads the JWK Sets clients publish at their jwks_uri and keeps
// them in memory for a short time. Nothing it reads is stored.
type clientKeySets struct {
	now    func() time.Time
	client *http.Client

	mu      sync.Mutex
	entries map[string]*clientKeySetEntry
}

// clientKeySetEntry is the kept set of one address. used is guarded by the
// mutex of clientKeySets, the rest by its own, which is held during a read so
// that callers waiting for the same address share it.
type clientKeySetEntry struct {
	used time.Time

	mu        sync.Mutex
	certs     []*x509.Certificate
	readAt    time.Time
	triedAt   time.Time
	lastError error
}

// newClientKeySets creates a clientKeySets. A nil allow refuses reserved and
// internal addresses; nil roots are the system's.
func newClientKeySets(now func() time.Time, allow netguard.AllowFunc, roots *x509.CertPool) *clientKeySets {
	transport := netguard.GuardedTransport(netguard.TransportConfig{
		Allow:                  allow,
		DialTimeout:            clientKeySetReadTimeout,
		TLSHandshakeTimeout:    clientKeySetReadTimeout,
		ResponseHeaderTimeout:  clientKeySetReadTimeout,
		MaxResponseHeaderBytes: clientKeySetMaxBytes,
		MaxIdleConns:           clientKeySetMaxIdleConns,
		IdleConnTimeout:        clientKeySetTTL,
	})
	// Outgoing connections are TLS 1.3 only, as every other client of the
	// project: a host that offers less cannot supply a client's certificates.
	tlsConfig := &tls.Config{}
	if transport.TLSClientConfig != nil {
		tlsConfig = transport.TLSClientConfig.Clone()
	}
	tlsConfig.MinVersion = tls.VersionTLS13
	tlsConfig.RootCAs = roots
	transport.TLSClientConfig = tlsConfig
	return &clientKeySets{
		now: now,
		client: &http.Client{
			Transport: transport,
			Timeout:   clientKeySetReadTimeout,
			// The set is at the registered address or nowhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		entries: make(map[string]*clientKeySetEntry),
	}
}

// verify returns nil when cert is in the set at uri. The address is read when
// the kept set is too old or does not hold cert, at most once per
// clientKeySetRetryAfter.
func (s *clientKeySets) verify(ctx context.Context, uri string, cert *x509.Certificate) error {
	e := s.entry(uri)
	e.mu.Lock()
	defer e.mu.Unlock()

	now := s.now()
	if now.Sub(e.readAt) >= clientKeySetTTL {
		e.certs = nil
	}
	if slices.ContainsFunc(e.certs, cert.Equal) {
		return nil
	}
	if now.Sub(e.triedAt) >= clientKeySetRetryAfter {
		certs, err := s.read(ctx, uri)
		// From the end of the read: a slow address must not make each waiting
		// caller read it again.
		e.triedAt, e.lastError = s.now(), err
		if err == nil {
			e.certs, e.readAt = certs, e.triedAt
		}
	}
	if e.lastError != nil {
		return e.lastError
	}
	if !slices.ContainsFunc(e.certs, cert.Equal) {
		return ErrMTLSThumbprintMismatch
	}
	return nil
}

// entry returns the kept set of uri and forgets those not used for a while.
func (s *clientKeySets) entry(uri string) *clientKeySetEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for key, e := range s.entries {
		if now.Sub(e.used) >= clientKeySetTTL {
			delete(s.entries, key)
		}
	}
	e, ok := s.entries[uri]
	if !ok {
		e = &clientKeySetEntry{}
		s.entries[uri] = e
	}
	e.used = now
	return e
}

// read fetches the certificates of the set at uri. A key it cannot use is
// passed over: the client publishes the set for other servers too. The read
// outlives its caller, since others wait for the same answer.
func (s *clientKeySets) read(ctx context.Context, uri string) ([]*x509.Certificate, error) {
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, &MTLSKeySetReadError{Reason: "request", Cause: err}
	}
	req.Header.Set("Accept", "application/jwk-set+json, application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		var refused *netguard.AddressNotPermittedError
		if errors.As(err, &refused) {
			return nil, ErrMTLSKeySetAddressRefused
		}
		return nil, &MTLSKeySetReadError{Reason: "request", Cause: err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, &MTLSKeySetReadError{Reason: "status " + strconv.Itoa(resp.StatusCode)}
	}
	body, err := netguard.ReadLimited(resp.Body, clientKeySetMaxBytes)
	if err != nil {
		return nil, &MTLSKeySetReadError{Reason: "answer", Cause: err}
	}
	keys, err := decodeKeySet(body)
	if err != nil {
		return nil, &MTLSKeySetReadError{Reason: "answer", Cause: err}
	}
	certs := make([]*x509.Certificate, 0, len(keys))
	for _, raw := range keys {
		if cert, err := keyCertificate(raw); err == nil {
			certs = append(certs, cert)
		}
	}
	return certs, nil
}
