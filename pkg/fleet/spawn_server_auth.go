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

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// THE NODE LINK IS MUTUAL TLS. The fleet node serves its runtime service only
// over TLS 1.3 with a client certificate the cluster CA verified, and every
// call -- unary or stream -- is accepted only from a cluster member's
// node-link client credential (NodeLinkControlPlaneExtension). The one plain-text path is the embedded node's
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
// the caller set. A configuration that picks its own per-connection settings
// (GetConfigForClient) is refused: that callback could replace the client
// verification this link depends on.
func nodeLinkTLS(addr string, base *tls.Config) (*tls.Config, error) {
	if base == nil {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "a server TLS configuration"}
	}
	if base.GetConfigForClient != nil {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "a server TLS configuration without GetConfigForClient"}
	}
	if len(base.Certificates) == 0 && base.GetCertificate == nil {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "the node's certificate"}
	}
	if base.ClientCAs == nil {
		return nil, &SpawnServerTLSRequiredError{Addr: addr, Missing: "the cluster CA (client CAs)"}
	}
	cfg := base.Clone()
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	if cfg.MinVersion < tls.VersionTLS13 {
		cfg.MinVersion = tls.VersionTLS13
	}
	return cfg, nil
}

// checkCaller accepts a call only from the control plane: a TLS peer whose
// certificate chain the handshake verified against the cluster CA and whose
// leaf is a cluster member's node-link client credential
// (IsNodeLinkControlPlaneCertificate). The names a certificate carries do not
// make it the control plane's. The in-process listener has no peer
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
	if !IsNodeLinkControlPlaneCertificate(chains[0][0]) {
		return status.Error(codes.Unauthenticated, "node link: the caller is not the control plane")
	}
	return nil
}

// unaryCallerInterceptor checks the caller of every unary call.
func (s *GRPCSpawnServer) unaryCallerInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if err := s.checkCaller(ctx); err != nil {
		return nil, err
	}
	if s.onCallAccepted != nil && info != nil {
		s.onCallAccepted(info.FullMethod)
	}
	return handler(ctx, req)
}

// streamCallerInterceptor checks the caller of every stream.
func (s *GRPCSpawnServer) streamCallerInterceptor(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if err := s.checkCaller(ss.Context()); err != nil {
		return err
	}
	if s.onCallAccepted != nil && info != nil {
		s.onCallAccepted(info.FullMethod)
	}
	return handler(srv, ss)
}
