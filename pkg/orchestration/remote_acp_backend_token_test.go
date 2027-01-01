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

package orchestration

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/metadata"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// TestRemoteACPBackend_AuthCtx_InProcessSendsTenantAndNoBearer: a backend on
// an InProcessListener (the in-process bufconn path of embedded agents) names
// the tenant and the agent of its calls and attaches no credential.
func TestRemoteACPBackend_AuthCtx_InProcessSendsTenantAndNoBearer(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, &fakeDaemonServer{})
	reg := newDaemonRegistration()
	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      reg,
		Backend:           "acp",
		Logger:            &peerTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := b.CloseAll(); closeErr != nil {
			t.Errorf("CloseAll: %v", closeErr)
		}
	})

	md, ok := metadata.FromOutgoingContext(b.authCtx(context.Background()))
	if !ok {
		t.Fatal("authCtx attached no outgoing metadata")
	}
	if got := md.Get("authorization"); len(got) != 0 {
		t.Errorf("authorization = %v, want none", got)
	}
	if got := md.Get("x-quicbaas-tenant"); len(got) != 1 || got[0] != reg.TenantID {
		t.Errorf("x-quicbaas-tenant = %v, want [%s]", got, reg.TenantID)
	}
	if got := md.Get("x-quicbaas-agent-id"); len(got) != 1 || got[0] != reg.ID {
		t.Errorf("x-quicbaas-agent-id = %v, want [%s]", got, reg.ID)
	}
}

// TestRemoteACPBackend_OutgoingCallsCarryNoBearer reads the metadata a fleet
// node receives with the backend's unary and streaming calls: the tenant and
// the agent, and no authorization. The node authenticates the control plane by
// the client certificate of the connection.
func TestRemoteACPBackend_OutgoingCallsCarryNoBearer(t *testing.T) {
	t.Parallel()
	ca, caKey, pool := mintLinkCA(t)
	controlPlane := mintLinkLeaf(t, ca, caKey, "control-plane.quicbaas.test", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	served := mintLinkLeaf(t, ca, caKey, "node-a", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	node, addr := serveRecordingNode(t, served, pool)

	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: &FleetNode{
			ID:       "agent-a",
			TenantID: "tenant-a",
			Name:     "node-a",
			Host:     addr,
			Backend:  "acp",
			Kind:     FleetNodeKindDaemon,
			Metadata: map[string]string{
				FleetNodePrincipalMetadataKey:    "node-a",
				FleetNodePrincipalKeyMetadataKey: qrdbsdk.ComputeSPKIThumbprint(served.Leaf),
			},
		},
		Backend: "acp",
		Logger:  &peerTestLogger{},
		ClientTLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{controlPlane},
			RootCAs:      pool,
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.CloseAll() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The recording node implements little of the service, so most calls end
	// in an error; what matters is the metadata each arrived with.
	_, _ = b.Spawn(ctx, &SpawnRequest{ProjectID: "project-1"})
	_, _ = b.Status(ctx, "session-1")
	_, _ = b.ListModels(ctx)
	_ = b.Close(ctx, "session-1")
	_, _ = b.Prompt(ctx, &PromptRequest{SessionID: "session-1", Prompt: "hi"})
	if chunks, inferErr := b.Infer(ctx, &InferRequest{Backend: "acp", Prompt: "hi"}); inferErr == nil {
		for chunk := range chunks {
			_ = chunk
		}
	}
	client, err := b.client(ctx)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if relayErr := b.openSigningRelay(ctx, client, "session-1", "unused.sock", nil); relayErr == nil {
		t.Fatal("the recording node attached a signing relay it does not implement")
	}

	node.mu.Lock()
	defer node.mu.Unlock()
	for _, method := range []string{
		// Unary calls.
		proto.FleetRuntime_Spawn_FullMethodName,
		proto.FleetRuntime_Status_FullMethodName,
		proto.FleetRuntime_ListModels_FullMethodName,
		proto.FleetRuntime_Close_FullMethodName,
		// Streaming calls.
		proto.FleetRuntime_Prompt_FullMethodName,
		proto.FleetRuntime_Infer_FullMethodName,
		proto.FleetRuntime_SigningRelay_FullMethodName,
	} {
		md, ok := node.md[method]
		if !ok {
			t.Errorf("%s did not reach the node", method)
			continue
		}
		if got := md.Get("authorization"); len(got) != 0 {
			t.Errorf("%s carried authorization %v, want none", method, got)
		}
		if got := md.Get("x-quicbaas-tenant"); len(got) != 1 || got[0] != "tenant-a" {
			t.Errorf("%s: x-quicbaas-tenant = %v, want [tenant-a]", method, got)
		}
		if got := md.Get("x-quicbaas-agent-id"); len(got) != 1 || got[0] != "agent-a" {
			t.Errorf("%s: x-quicbaas-agent-id = %v, want [agent-a]", method, got)
		}
	}
	if len(node.auth) != 0 {
		t.Errorf("authorization values received = %v, want none", node.auth)
	}
}

// requireNoClientCertificateRefusal fails unless a construction was refused
// for a missing control-plane certificate and returned no backend.
func requireNoClientCertificateRefusal(t *testing.T, what string, b *RemoteACPBackend, err error) {
	t.Helper()
	var required *RemoteBackendTLSRequiredError
	if !errors.As(err, &required) || !errors.Is(err, ErrRemoteBackendInsecureTransport) {
		t.Fatalf("%s: error = %v, want *RemoteBackendTLSRequiredError", what, err)
	}
	if b != nil {
		t.Fatalf("%s: no backend may be returned alongside an error", what)
	}
}

// withoutClientCertificate is the link's TLS without the control plane's
// certificate.
func withoutClientCertificate(t *testing.T) *tls.Config {
	cfg := testDaemonTLS(t)
	cfg.Certificates = nil
	return cfg
}

// TestNewRemoteACPBackend_RefusesNetworkDialWithoutClientCertificate: the node
// authenticates the control plane by its client certificate, so a backend that
// dials the network without one is refused with a typed error; with one it
// builds.
func TestNewRemoteACPBackend_RefusesNetworkDialWithoutClientCertificate(t *testing.T) {
	t.Parallel()
	build := func(cfg *tls.Config) (*RemoteACPBackend, error) {
		return NewRemoteACPBackend(RemoteACPBackendDeps{
			Registration:    newDaemonRegistration(),
			Backend:         "acp",
			Logger:          &peerTestLogger{},
			ClientTLSConfig: cfg,
		})
	}

	b, err := build(nil)
	requireNoClientCertificateRefusal(t, "no TLS configuration", b, err)
	b, err = build(withoutClientCertificate(t))
	requireNoClientCertificateRefusal(t, "no client certificate", b, err)

	b, err = build(testDaemonTLS(t))
	if err != nil {
		t.Fatalf("with a client certificate: %v", err)
	}
	if closeErr := b.CloseAll(); closeErr != nil {
		t.Errorf("CloseAll: %v", closeErr)
	}
}

// TestNewRemoteACPBackend_ACustomDialerIsNoCertificateExemption: a ConnDialer
// can return a connection to any address, so a backend built on one still
// needs the link's client certificate; only an InProcessListener may omit it,
// and the two together are refused because the backend could not say which one
// its RPCs use.
func TestNewRemoteACPBackend_ACustomDialerIsNoCertificateExemption(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, &fakeDaemonServer{})
	build := func(cfg *tls.Config) (*RemoteACPBackend, error) {
		return NewRemoteACPBackend(RemoteACPBackendDeps{
			Registration:    newDaemonRegistration(),
			Backend:         "acp",
			Logger:          &peerTestLogger{},
			ClientTLSConfig: cfg,
			ConnDialer:      daemon.dialer(),
		})
	}

	b, err := build(nil)
	requireNoClientCertificateRefusal(t, "ConnDialer without a TLS configuration", b, err)
	b, err = build(withoutClientCertificate(t))
	requireNoClientCertificateRefusal(t, "ConnDialer without a client certificate", b, err)
	b, err = build(unverifiedTLS())
	if !errors.Is(err, ErrRemoteBackendInsecureTransport) || b != nil {
		t.Fatalf("ConnDialer with verification off: backend %v, error %v; want nil, ErrRemoteBackendInsecureTransport", b, err)
	}

	b, err = NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &peerTestLogger{},
		ClientTLSConfig:   testDaemonTLS(t),
		ConnDialer:        daemon.dialer(),
		InProcessListener: daemon.lis,
	})
	if !errors.Is(err, ErrRemoteBackendDialerConflict) || b != nil {
		t.Fatalf("InProcessListener with ConnDialer: backend %v, error %v; want nil, ErrRemoteBackendDialerConflict", b, err)
	}
}
