//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

const (
	dialNodeName      = "node-link-a"
	dialNodeTenant    = "tenant-node-link"
	dialNodeBackend   = "acp"
	dialNodeSessionID = "sess-node-link"
	dialNodeProject   = "project-node-link"
)

// dialNodeBackendStub is the agent backend the node serves: it claims one
// session and answers a prompt with the prompt's own words.
type dialNodeBackendStub struct{}

func (dialNodeBackendStub) Spawn(_ context.Context, req *orchestration.SpawnRequest) (*orchestration.Session, error) {
	return &orchestration.Session{ID: dialNodeSessionID, WorkDir: req.WorkDir}, nil
}

func (dialNodeBackendStub) Prompt(_ context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return &orchestration.PromptResponse{
		SessionID:  req.SessionID,
		Content:    []orchestration.ContentBlock{{Type: "text", Text: "node answered: " + req.Prompt}},
		StopReason: "end_turn",
	}, nil
}

func (dialNodeBackendStub) Status(_ context.Context, id string) (*orchestration.SessionStatus, error) {
	return &orchestration.SessionStatus{SessionID: id}, nil
}

func (dialNodeBackendStub) Close(context.Context, string) error { return nil }

func (dialNodeBackendStub) Capabilities() orchestration.BackendCapabilities {
	return orchestration.BackendCapabilities{Kind: orchestration.BackendKindAgent}
}

func (dialNodeBackendStub) Type() string         { return dialNodeBackend }
func (dialNodeBackendStub) ToolGuidance() string { return "" }

// dialNodeBearer is the bearer token source the control plane sends the node.
type dialNodeBearer struct{}

func (dialNodeBearer) Token(context.Context) (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: "node-link-bearer"}, nil
}

// dialNode is a fleet node serving the node link on loopback with the
// certificate the server's fleet node issuer gave it.
type dialNode struct {
	addr      string
	principal string
	keyPin    string
	cert      tls.Certificate
}

// startDialNode issues a fleet node certificate through srv's platform CA and
// serves the node link with it, accepting callers whose certificates chain to
// clientCAs (the issuing CA's chain when nil).
func startDialNode(t *testing.T, srv *Server, clientCAs *x509.CertPool) *dialNode {
	t.Helper()
	issuer, err := service.NewXKMSFleetNodeCertIssuer(srv.xkmsCA)
	require.NoError(t, err)
	issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
		TenantID: dialNodeTenant,
		Hostname: dialNodeName,
	})
	require.NoError(t, err)
	t.Cleanup(issued.PrivateKey.Destroy)
	cert, err := tls.X509KeyPair(issued.CertPEM, append([]byte(nil), issued.PrivateKey.Bytes()...))
	require.NoError(t, err)
	if clientCAs == nil {
		clientCAs = x509.NewCertPool()
		require.True(t, clientCAs.AppendCertsFromPEM(issued.CAPEM))
	}

	rt, err := fleet.NewRuntime(fleet.RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{dialNodeBackend: dialNodeBackendStub{}},
		SandboxPolicy: sandboxpolicy.SandboxPolicyOptIn,
		Logger:        strictNoopLogger{},
	})
	require.NoError(t, err)
	spawn, err := fleet.NewGRPCSpawnServer(fleet.GRPCSpawnServerDeps{
		Runtime:         rt,
		BindAddr:        "127.0.0.1:0",
		Logger:          strictNoopLogger{},
		ServerTLSConfig: fleet.NodeLinkServerTLSConfig(cert, clientCAs),
	})
	require.NoError(t, err)
	spawn.SetIdentity(&orchestration.AgentIdentity{
		AgentID:  dialNodeName,
		TenantID: dialNodeTenant,
		Role:     "worker",
		Scopes: []string{
			orchestration.AgentScopeRuntimeSpawn,
			orchestration.AgentScopeRuntimePrompt,
			orchestration.AgentScopeRuntimeStatus,
		},
	})
	require.NoError(t, spawn.Start(context.Background()))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = spawn.Stop(ctx)
	})
	return &dialNode{
		addr:      spawn.Addr(),
		principal: issued.ParsedCert.Subject.CommonName,
		keyPin:    qrdbsdk.ComputeSPKIThumbprint(issued.ParsedCert),
		cert:      cert,
	}
}

// dialNodeLink builds the backend for the node registered as principal with
// keyPin, dialed with linkTLS.
func dialNodeLink(t *testing.T, node *dialNode, principal, keyPin string, linkTLS *tls.Config) *orchestration.RemoteACPBackend {
	t.Helper()
	b, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration: &fleetregistry.FleetNode{
			ID:       principal,
			TenantID: dialNodeTenant,
			Name:     principal,
			Host:     node.addr,
			Backend:  dialNodeBackend,
			Kind:     fleetregistry.FleetNodeKindDaemon,
			Metadata: map[string]string{
				fleetregistry.FleetNodePrincipalMetadataKey:    principal,
				fleetregistry.FleetNodePrincipalKeyMetadataKey: keyPin,
			},
		},
		Backend:         dialNodeBackend,
		TokenSource:     dialNodeBearer{},
		ClientTLSConfig: linkTLS,
		Logger:          strictNoopLogger{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.CloseAll() })
	return b
}

func dialNodeSpawn(b *orchestration.RemoteACPBackend) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := b.Spawn(ctx, &orchestration.SpawnRequest{ProjectID: dialNodeProject})
	return err
}

// The server dials a node it issued a certificate to over mutual TLS with its
// node-link client credential (nodeLinkClientTLS), and the spawn, prompt and
// stop cross the link.
func TestNodeLinkDial_SpawnPromptStopWithTheServerCredential(t *testing.T) {
	srv := newClientCATestServer(t, true, "")
	node := startDialNode(t, srv, nil)
	linkTLS := srv.nodeLinkClientTLS()
	require.NotNil(t, linkTLS, "the node-link TLS is not available")

	b := dialNodeLink(t, node, node.principal, node.keyPin, linkTLS)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := b.Spawn(ctx, &orchestration.SpawnRequest{ProjectID: dialNodeProject})
	require.NoError(t, err)
	require.Equal(t, dialNodeSessionID, session.ID)

	resp, err := b.Prompt(ctx, &orchestration.PromptRequest{
		SessionID: session.ID,
		ProjectID: dialNodeProject,
		Prompt:    "hello over the node link",
	})
	require.NoError(t, err)
	var text strings.Builder
	for _, block := range resp.Content {
		text.WriteString(block.Text)
	}
	require.Equal(t, "node answered: hello over the node link", text.String())
	require.NoError(t, b.Close(ctx, session.ID))
}

// The server sends nothing to a node whose certificate does not name the
// identity its registration records, or whose key is not the pinned one.
func TestNodeLinkDial_IdentityAndKeyArePinned(t *testing.T) {
	srv := newClientCATestServer(t, true, "")
	node := startDialNode(t, srv, nil)
	linkTLS := srv.nodeLinkClientTLS()
	require.NotNil(t, linkTLS)

	require.Error(t, dialNodeSpawn(dialNodeLink(t, node, "node-link-b", node.keyPin, linkTLS)),
		"a node whose certificate names another identity was reached")

	other, err := service.NewXKMSFleetNodeCertIssuer(srv.xkmsCA)
	require.NoError(t, err)
	issued, err := other.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
		TenantID: dialNodeTenant,
		Hostname: dialNodeName,
	})
	require.NoError(t, err)
	defer issued.PrivateKey.Destroy()
	otherPin := qrdbsdk.ComputeSPKIThumbprint(issued.ParsedCert)
	require.NotEqual(t, node.keyPin, otherPin)
	require.Error(t, dialNodeSpawn(dialNodeLink(t, node, node.principal, otherPin, linkTLS)),
		"a node holding another key than the pinned one was reached")
}

// A caller without the server's node-link credential is refused by the node,
// and a node that does not trust the server's CA refuses the server.
func TestNodeLinkDial_ForeignCertificatesAreRefused(t *testing.T) {
	srv := newClientCATestServer(t, true, "")
	node := startDialNode(t, srv, nil)
	linkTLS := srv.nodeLinkClientTLS()
	require.NotNil(t, linkTLS)

	// The node's own certificate chains to the trusted CA but is not the
	// control plane's node-link credential.
	impostor := linkTLS.Clone()
	impostor.GetClientCertificate = nil
	impostor.Certificates = []tls.Certificate{node.cert}
	require.Error(t, dialNodeSpawn(dialNodeLink(t, node, node.principal, node.keyPin, impostor)),
		"a caller without the control plane's node-link credential was served")

	foreign := buildSelfSignedTLSCert(t)
	foreignLeaf, err := x509.ParseCertificate(foreign.Certificate[0])
	require.NoError(t, err)
	foreignPool := x509.NewCertPool()
	foreignPool.AddCert(foreignLeaf)
	distrusting := startDialNode(t, srv, foreignPool)
	require.Error(t, dialNodeSpawn(dialNodeLink(t, distrusting, distrusting.principal, distrusting.keyPin, linkTLS)),
		"a node that trusts another CA accepted the server's credential")
}
