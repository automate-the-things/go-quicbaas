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

package fleet

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"slices"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// THE NODE LINK IS MUTUAL TLS. The fleet node serves its runtime service only
// over TLS 1.3 with a client certificate the cluster CA verified, and every
// call -- unary or stream -- is accepted only from a certificate that names
// the control plane. The one plain-text path is the embedded node's
// in-process listener (GRPCSpawnServerDeps.InProcessListener), which nothing
// outside the process can reach.

// SpawnServerTLSRequiredError reports a node server that was given no means
// to serve the node link with mutual TLS. It has no plain-text fallback.
type SpawnServerTLSRequiredError struct {
	// Addr is the address the server was to listen on.
	Addr string
	// Missing names what the server lacks.
	Missing string
}

func (e *SpawnServerTLSRequiredError) Error() string {
	return "fleet: the node link on " + e.Addr + " serves mutual TLS only; " + e.Missing + " is required"
}

// NodeLinkServerTLSConfig is the TLS configuration the fleet node serves its
// runtime link with: the node's enrollment certificate, and client
// certificates required and verified against the cluster CA.
func NodeLinkServerTLSConfig(cert tls.Certificate, clusterCAs *x509.CertPool) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    clusterCAs,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}
}

// nodeLinkTLS validates a caller's server TLS configuration and returns a
// copy that requires and verifies a client certificate over TLS 1.3, whatever
// the caller set.
func nodeLinkTLS(addr string, base *tls.Config, controlPlane []string) (*tls.Config, error) {
	if base == nil {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "a server TLS configuration"}
	}
	if len(base.Certificates) == 0 && base.GetCertificate == nil && base.GetConfigForClient == nil {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "the node's certificate"}
	}
	if base.ClientCAs == nil {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "the cluster CA (client CAs)"}
	}
	if len(controlPlane) == 0 {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "the control plane's identity"}
	}
	cfg := base.Clone()
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	if cfg.MinVersion < tls.VersionTLS13 {
		cfg.MinVersion = tls.VersionTLS13
	}
	return cfg, nil
}

// controlPlaneIdentities is the set of names a caller is accepted under: one
// and more, trimmed, without blanks or case-insensitive repeats.
func controlPlaneIdentities(one string, more []string) []string {
	var out []string
	for _, name := range append([]string{one}, more...) {
		name = strings.TrimSpace(name)
		if name == "" || slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, name) }) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// certificateNames reports whether a verified certificate names identity:
// as its subject common name, a DNS name, an IP address or a URI.
func certificateNames(leaf *x509.Certificate, identity string) bool {
	identity = strings.TrimSpace(identity)
	if leaf == nil || identity == "" {
		return false
	}
	if leaf.Subject.CommonName == identity {
		return true
	}
	for _, name := range leaf.DNSNames {
		if strings.EqualFold(name, identity) {
			return true
		}
	}
	if ip := net.ParseIP(identity); ip != nil {
		for _, addr := range leaf.IPAddresses {
			if addr.Equal(ip) {
				return true
			}
		}
	}
	for _, uri := range leaf.URIs {
		if uri != nil && uri.String() == identity {
			return true
		}
	}
	return false
}

// checkCaller accepts a call only from the control plane: a TLS peer whose
// certificate chain the handshake verified against the cluster CA and whose
// leaf names a cluster member (controlPlaneIdentities). The in-process listener has no peer
// certificate and needs none.
func (s *GRPCSpawnServer) checkCaller(ctx context.Context) error {
	if s.inProcess {
		return nil
	}
	p, ok := peer.FromContext(ctx)
	if !ok || p == nil {
		return status.Error(codes.Unauthenticated, "node link: no peer")
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return status.Error(codes.Unauthenticated, "node link: the caller did not use mutual TLS")
	}
	chains := info.State.VerifiedChains
	if len(chains) == 0 || len(chains[0]) == 0 {
		return status.Error(codes.Unauthenticated, "node link: the caller presented no verified certificate")
	}
	leaf := chains[0][0]
	if !slices.ContainsFunc(s.controlPlaneIdentities, func(name string) bool { return certificateNames(leaf, name) }) {
		return status.Error(codes.Unauthenticated, "node link: the caller is not the control plane")
	}
	return nil
}

// unaryCallerInterceptor checks the caller of every unary call.
func (s *GRPCSpawnServer) unaryCallerInterceptor(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if err := s.checkCaller(ctx); err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

// streamCallerInterceptor checks the caller of every stream.
func (s *GRPCSpawnServer) streamCallerInterceptor(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if err := s.checkCaller(ss.Context()); err != nil {
		return err
	}
	return handler(srv, ss)
}
