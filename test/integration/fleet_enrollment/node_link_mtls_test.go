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

//go:build integration && rest

package fleet_enrollment_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/netport"
)

// The node link between the control plane and a fleet node is mutual TLS: the
// node serves its runtime service only to a client certificate that names the
// control plane, and the control plane dials only with its certificate and
// sends nothing to a node whose certificate does not name the identity its
// registration records. The tests below run the fleet node as its own process
// (this test binary, re-executed) over a real TCP listener, so the link is
// exercised as it is deployed rather than through an in-process listener.

const (
	nodeLinkControlPlane = "control-plane.quicbaas.test"
	nodeLinkNodeName     = "node-link-a"
	nodeLinkTenant       = "tenant-node-link"
	nodeLinkBackend      = "acp"
	nodeLinkSessionID    = "sess-node-link"

	// nodeLinkChildEnv carries, to the re-executed test binary, the directory
	// holding the node's certificate, key and cluster CA, the control plane's
	// name and the node's tenant. Its presence is what makes
	// TestNodeLinkMTLS_FleetNodeProcess serve a node.
	nodeLinkChildEnv = "QUICBAAS_NODE_LINK_TEST_DIR"

	// nodeLinkTrustDomain is the SPIFFE trust domain of the control plane
	// the issued-certificate test boots.
	nodeLinkTrustDomain = "node-link.quicbaas.test"
)

// nodeLinkPKI is a cluster CA and the certificates it issued for one test.
type nodeLinkPKI struct {
	ca    *x509.Certificate
	caKey *ecdsa.PrivateKey
	pool  *x509.CertPool
}

func newNodeLinkPKI(t *testing.T) *nodeLinkPKI {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "node link test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return &nodeLinkPKI{ca: ca, caKey: key, pool: pool}
}

// issue returns a loopback certificate named cn, for both TLS roles, carrying
// exts, and its PEM encodings.
func (p *nodeLinkPKI) issue(t *testing.T, cn string, exts ...pkix.Extension) (tls.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},

		ExtraExtensions: exts,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.caKey)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	return pair, certPEM, keyPEM
}

func (p *nodeLinkPKI) caPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.ca.Raw})
}

// nodeLinkBackendStub is the agent backend the fleet node process serves: it
// claims one session and answers a prompt with the prompt's own words.
type nodeLinkBackendStub struct {
	mu     sync.Mutex
	closed bool
}

func (b *nodeLinkBackendStub) Spawn(_ context.Context, req *orchestration.SpawnRequest) (*orchestration.Session, error) {
	return &orchestration.Session{ID: nodeLinkSessionID, WorkDir: req.WorkDir}, nil
}

func (b *nodeLinkBackendStub) Prompt(_ context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return &orchestration.PromptResponse{
		SessionID:  req.SessionID,
		Content:    []orchestration.ContentBlock{{Type: "text", Text: "node answered: " + req.Prompt}},
		StopReason: "end_turn",
	}, nil
}

func (b *nodeLinkBackendStub) Status(_ context.Context, id string) (*orchestration.SessionStatus, error) {
	return &orchestration.SessionStatus{SessionID: id}, nil
}

func (b *nodeLinkBackendStub) Close(context.Context, string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

func (b *nodeLinkBackendStub) Capabilities() orchestration.BackendCapabilities {
	return orchestration.BackendCapabilities{Kind: orchestration.BackendKindAgent}
}

func (b *nodeLinkBackendStub) Type() string         { return nodeLinkBackend }
func (b *nodeLinkBackendStub) ToolGuidance() string { return "" }

// TestNodeLinkMTLS_FleetNodeProcess is the fleet node process of the tests
// below. Run by `go test` directly it has no node to serve and returns; the
// tests re-execute this binary with nodeLinkChildEnv set to run it.
func TestNodeLinkMTLS_FleetNodeProcess(t *testing.T) {
	dir := os.Getenv(nodeLinkChildEnv)
	if dir == "" {
		return
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "node.crt"), filepath.Join(dir, "node.key"))
	require.NoError(t, err)
	caPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	require.NoError(t, err)
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(caPEM))
	tenant, err := os.ReadFile(filepath.Join(dir, "tenant"))
	require.NoError(t, err)

	rt, err := fleet.NewRuntime(fleet.RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{nodeLinkBackend: &nodeLinkBackendStub{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        newTestLogger(t),
	})
	require.NoError(t, err)
	srv, err := fleet.NewGRPCSpawnServer(fleet.GRPCSpawnServerDeps{
		Runtime:         rt,
		BindAddr:        "127.0.0.1:0",
		Logger:          newTestLogger(t),
		ServerTLSConfig: fleet.NodeLinkServerTLSConfig(cert, pool),
	})
	require.NoError(t, err)
	srv.SetIdentity(&orchestration.AgentIdentity{
		AgentID:  nodeLinkNodeName,
		TenantID: string(tenant),
		Role:     "worker",
		Scopes: []string{
			orchestration.AgentScopeRuntimeSpawn,
			orchestration.AgentScopeRuntimePrompt,
			orchestration.AgentScopeRuntimeStatus,
		},
	})
	require.NoError(t, srv.Start(context.Background()))

	// The address is published by rename, so the parent never reads half of it.
	tmp := filepath.Join(dir, "addr.tmp")
	require.NoError(t, os.WriteFile(tmp, []byte(srv.Addr()), 0o600))
	require.NoError(t, os.Rename(tmp, filepath.Join(dir, "addr")))

	// The node serves until the control plane's test closes its stdin.
	_, _ = io.Copy(io.Discard, os.Stdin)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, srv.Stop(ctx))
}

// nodeLinkNode is a fleet node process and what the control plane needs to
// reach it.
type nodeLinkNode struct {
	addr         string
	pki          *nodeLinkPKI
	controlPlane tls.Certificate
	// keyPin is the key thumbprint of the node's certificate, as an
	// enrolment records it.
	keyPin string
}

// startNodeLinkProcess mints the cluster CA, the node's and the control
// plane's certificates, starts the fleet node as a separate process and
// returns once it listens.
func startNodeLinkProcess(t *testing.T) *nodeLinkNode {
	t.Helper()
	pki := newNodeLinkPKI(t)
	nodePair, nodeCert, nodeKey := pki.issue(t, nodeLinkNodeName)
	// The control plane dials with its node-link credential: the CA marks it
	// as the control plane's.
	controlPlane, _, _ := pki.issue(t, nodeLinkControlPlane, fleet.NodeLinkControlPlaneExtension())
	addr := startFleetNodeProcess(t, nodeLinkFiles{
		nodeCert:     nodeCert,
		nodeKey:      nodeKey,
		caBundle:     pki.caPEM(),
		controlPlane: nodeLinkControlPlane,
		tenant:       nodeLinkTenant,
	})
	return &nodeLinkNode{addr: addr, pki: pki, controlPlane: controlPlane, keyPin: keyThumbprint(t, nodePair)}
}

// keyThumbprint is the key thumbprint of pair's leaf, as an enrolment records
// it.
func keyThumbprint(t *testing.T, pair tls.Certificate) string {
	t.Helper()
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	require.NoError(t, err)
	return qrdbsdk.ComputeSPKIThumbprint(leaf)
}

// nodeLinkFiles is what the fleet node process is started with: its
// certificate and key, the CA bundle it trusts, the name the control plane's
// certificate carries and the tenant it serves.
type nodeLinkFiles struct {
	nodeCert     []byte
	nodeKey      []byte
	caBundle     []byte
	controlPlane string
	tenant       string
}

// startFleetNodeProcess starts the fleet node as a separate process serving
// the node link with files and returns its address once it listens.
func startFleetNodeProcess(t *testing.T, files nodeLinkFiles) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string][]byte{
		"node.crt":      files.nodeCert,
		"node.key":      files.nodeKey,
		"ca.crt":        files.caBundle,
		"control-plane": []byte(files.controlPlane),
		"tenant":        []byte(files.tenant),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), content, 0o600))
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestNodeLinkMTLS_FleetNodeProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), nodeLinkChildEnv+"="+dir)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	var output strings.Builder
	cmd.Stdout = &output
	cmd.Stderr = &output
	require.NoError(t, cmd.Start())
	// The process is waited for once; its result is read after done closes,
	// by the cleanup and by the wait for its address alike.
	var waitErr error
	done := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		select {
		case <-done:
			if waitErr != nil {
				t.Errorf("fleet node process: %v\n%s", waitErr, output.String())
			}
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Errorf("fleet node process did not stop when its stdin closed\n%s", output.String())
		}
	})

	deadline := time.Now().Add(30 * time.Second)
	for {
		addr, readErr := os.ReadFile(filepath.Join(dir, "addr"))
		if readErr == nil && len(addr) > 0 {
			return string(addr)
		}
		select {
		case <-done:
			t.Fatalf("fleet node process exited before it listened: %v\n%s", waitErr, output.String())
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("fleet node process did not listen within 30s\n%s", output.String())
		}
	}
}

// nodeLinkBearer is the control plane's bearer token source for the node.
type nodeLinkBearer struct{}

func (nodeLinkBearer) Token(context.Context) (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: "node-link-bearer"}, nil
}

// remoteBackend is the control plane's backend for the node, registered as
// principal and dialed with the control plane's certificate.
func (n *nodeLinkNode) remoteBackend(t *testing.T, principal, keyPin string) *orchestration.RemoteACPBackend {
	t.Helper()
	b, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration: &orchestration.FleetNode{
			ID:       principal,
			TenantID: nodeLinkTenant,
			Name:     principal,
			Host:     n.addr,
			Backend:  nodeLinkBackend,
			Kind:     orchestration.FleetNodeKindDaemon,
			Metadata: map[string]string{
				orchestration.FleetNodePrincipalMetadataKey:    principal,
				orchestration.FleetNodePrincipalKeyMetadataKey: keyPin,
			},
		},
		Backend:     nodeLinkBackend,
		Logger:      newTestLogger(t),
		TokenSource: nodeLinkBearer{},
		ClientTLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{n.controlPlane},
			RootCAs:      n.pki.pool,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.CloseAll() })
	return b
}

// TestNodeLinkMTLS_SpawnPromptStopAcrossProcesses spawns a session on a fleet
// node in another process, prompts it and stops it, over the mutual-TLS link.
func TestNodeLinkMTLS_SpawnPromptStopAcrossProcesses(t *testing.T) {
	node := startNodeLinkProcess(t)
	spawnPromptStop(t, node.remoteBackend(t, nodeLinkNodeName, node.keyPin))
}

// spawnPromptStop spawns a session through b, prompts it and stops it.
func spawnPromptStop(t *testing.T, b *orchestration.RemoteACPBackend) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	session, err := b.Spawn(ctx, &orchestration.SpawnRequest{ProjectID: "project-node-link"})
	require.NoError(t, err)
	require.Equal(t, nodeLinkSessionID, session.ID)

	resp, err := b.Prompt(ctx, &orchestration.PromptRequest{
		SessionID: session.ID,
		ProjectID: "project-node-link",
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

// TestNodeLinkMTLS_CallerWithoutControlPlaneCertificateRefused shows the node
// accepts no call from a caller that does not present the control plane's
// certificate: one with no certificate, and one with another certificate the
// same cluster CA issued.
func TestNodeLinkMTLS_CallerWithoutControlPlaneCertificateRefused(t *testing.T) {
	node := startNodeLinkProcess(t)
	otherNode, _, _ := node.pki.issue(t, "node-link-b")

	callers := map[string][]tls.Certificate{
		"no certificate":             nil,
		"another node's certificate": {otherNode},
	}
	for name, certs := range callers {
		t.Run(name, func(t *testing.T) {
			conn, err := grpc.NewClient("passthrough:///"+node.addr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
				MinVersion:   tls.VersionTLS13,
				RootCAs:      node.pki.pool,
				ServerName:   nodeLinkNodeName,
				Certificates: certs,
			})))
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, callErr := proto.NewFleetRuntimeClient(conn).Spawn(ctx, &proto.SpawnSessionRequest{
				Backend:  nodeLinkBackend,
				TenantId: nodeLinkTenant,
			})
			require.Error(t, callErr, "the node accepted a spawn from a caller that is not the control plane")
		})
	}
}

// TestNodeLinkMTLS_NodeOfAnotherIdentityGetsNothing shows the control plane
// refuses a node whose certificate does not name the registration's identity:
// the spawn fails before it reaches the node.
func TestNodeLinkMTLS_NodeOfAnotherIdentityGetsNothing(t *testing.T) {
	node := startNodeLinkProcess(t)
	b := node.remoteBackend(t, "node-link-registered-elsewhere", node.keyPin)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := b.Spawn(ctx, &orchestration.SpawnRequest{ProjectID: "project-node-link"})
	require.Error(t, err)
	var identityErr *orchestration.RemoteBackendNodeIdentityError
	require.True(t, errors.As(err, &identityErr) || strings.Contains(err.Error(), "its registration names"),
		"spawn error = %v, want the node identity refusal", err)
}

// TestNodeLinkMTLS_NodeWithAnotherKeyGetsNothing shows the control plane
// refuses a node whose certificate names the registration's identity but
// carries another key than the one recorded at enrolment: the spawn fails
// before it reaches the node.
func TestNodeLinkMTLS_NodeWithAnotherKeyGetsNothing(t *testing.T) {
	node := startNodeLinkProcess(t)
	enrolled, _, _ := node.pki.issue(t, nodeLinkNodeName)
	b := node.remoteBackend(t, nodeLinkNodeName, keyThumbprint(t, enrolled))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := b.Spawn(ctx, &orchestration.SpawnRequest{ProjectID: "project-node-link"})
	require.Error(t, err)
	var keyErr *orchestration.RemoteBackendNodeKeyError
	require.True(t, errors.As(err, &keyErr) || strings.Contains(err.Error(), "its registration records key"),
		"spawn error = %v, want the node key refusal", err)
}

// startNodeLinkControlPlane boots a control plane with its own certificate
// authority, the way a plain install boots: the server creates its CA and
// issues its own TLS certificate.
func startNodeLinkControlPlane(t *testing.T) (*server.Server, *config.Config) {
	t.Helper()
	ports, err := netport.Reserve(1)
	require.NoError(t, err)
	dir := t.TempDir()

	cfg := config.DefaultConfig()
	cfg.IAM.SPIFFETrustDomain = nodeLinkTrustDomain
	cfg.Storage.DataDir = filepath.Join(dir, "data")
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Raft.RaftAddress = net.JoinHostPort("127.0.0.1", strconv.Itoa(ports[0]))
	cfg.Raft.ListenAddress = cfg.Raft.RaftAddress
	cfg.Server.REST.Port = 0
	cfg.Security.TLSEnabled = true
	cfg.KMS.Enabled = false
	cfg.Secrets.Enabled = false
	cfg.Vector.Enabled = false
	cfg.TimeSeries.Enabled = false
	cfg.Logging.Level = "error"
	cfg.Server.Embedded = true

	srv, err := server.NewServer(cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	require.NoError(t, srv.Start())
	require.NotNil(t, srv.CA(), "the control plane has no certificate authority")
	return srv, cfg
}

// controlPlaneCertificate returns the TLS certificate the control plane
// serves, as its certificate authority holds it, and checks it is the one the
// server wrote beside its CA chain at boot.
func controlPlaneCertificate(t *testing.T, ca xkmssdk.TrustedCA, cfg *config.Config) (*tls.Certificate, *x509.Certificate) {
	t.Helper()
	attrs, err := xkmssdk.KeyAttributesFromConfig(context.Background(), &xkmssdk.KeyConfig{
		KeyAlgorithm:       xkmssdk.AlgorithmECDSA,
		KeyType:            xkmssdk.KeyTypeStringTLS,
		Hash:               xkmssdk.HashSHA256,
		SignatureAlgorithm: xkmssdk.SigECDSAWithSHA256,
		StoreType:          xkmssdk.StoreSoftware,
		ECCConfig:          &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP256},
	})
	require.NoError(t, err)
	attrs.CN = cfg.Server.Host
	served, err := ca.ServerTLSConfig(context.Background(), attrs, false)
	require.NoError(t, err)

	var cert *tls.Certificate
	switch {
	case len(served.Certificates) > 0:
		cert = &served.Certificates[0]
	case served.GetCertificate != nil:
		cert, err = served.GetCertificate(&tls.ClientHelloInfo{})
		require.NoError(t, err)
	}
	require.NotNil(t, cert, "the control plane serves no certificate")
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)

	onDisk, err := os.ReadFile(cfg.Security.TLSCertFile)
	require.NoError(t, err)
	block, _ := pem.Decode(onDisk)
	require.NotNil(t, block, "the server certificate file holds no PEM block")
	require.True(t, bytes.Equal(block.Bytes, leaf.Raw),
		"the certificate the CA holds for the server is not the one the server serves")
	return cert, leaf
}

// enrolOverMTLS enrols a fleet node through the register endpoint, served
// over TLS with the control plane's certificate and reached with the node's
// issued certificate, and returns the registration it wrote.
func enrolOverMTLS(t *testing.T, controlPlane *tls.Certificate, roots *x509.CertPool, serverName string,
	node tls.Certificate, advertise string,
) *orchestration.FleetNode {
	t.Helper()
	f := newEnrollmentFixture(t)
	endpoint := httptest.NewUnstartedServer(http.HandlerFunc(f.server.HandleFleetEnroll))
	endpoint.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{*controlPlane},
		ClientCAs:    roots,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}
	endpoint.StartTLS()
	t.Cleanup(endpoint.Close)

	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			RootCAs:      roots,
			ServerName:   serverName,
			Certificates: []tls.Certificate{node},
		}},
	}
	body, err := json.Marshal(map[string]any{
		"tenant_id":      enrollTenant,
		"hostname":       nodeLinkNodeName,
		"advertise_addr": advertise,
		"metadata":       map[string]string{"backends": nodeLinkBackend},
	})
	require.NoError(t, err)
	resp, err := client.Post(endpoint.URL+"/api/v1/fleet/enroll", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "enrol body: %s", answer)

	nodes, err := f.registry.ListFleetNodes(context.Background(), enrollTenant, &orchestration.FleetNodeFilter{})
	require.NoError(t, err)
	require.Len(t, nodes, 1, "the enrolment wrote no registration")
	return nodes[0]
}

// TestNodeLinkMTLS_EnrolThroughTheIssuerAndSpawn runs the node link on the
// certificates a control plane really holds: the node's certificate comes
// from the control plane's fleet node issuer, the node enrols with it over
// mutual TLS, and the control plane dials the registration the enrolment
// wrote with the certificate it serves; the spawn, prompt and stop then cross
// the link to the node's process.
func TestNodeLinkMTLS_EnrolThroughTheIssuerAndSpawn(t *testing.T) {
	srv, cfg := startNodeLinkControlPlane(t)
	ca := srv.CA()
	controlPlane, controlPlaneLeaf := controlPlaneCertificate(t, ca, cfg)
	bundle, err := ca.CABundle()
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(bundle))

	issuer, err := service.NewXKMSFleetNodeCertIssuer(ca)
	require.NoError(t, err)
	issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
		TenantID:          enrollTenant,
		Hostname:          nodeLinkNodeName,
		SPIFFETrustDomain: nodeLinkTrustDomain,
	})
	require.NoError(t, err)
	t.Cleanup(issued.PrivateKey.Destroy)
	var nodeKey []byte
	require.NoError(t, issued.PrivateKey.WithBytes(func(key []byte) error {
		nodeKey = append([]byte(nil), key...)
		return nil
	}))
	nodeCert, err := tls.X509KeyPair(issued.CertPEM, nodeKey)
	require.NoError(t, err)

	addr := startFleetNodeProcess(t, nodeLinkFiles{
		nodeCert:     issued.CertPEM,
		nodeKey:      nodeKey,
		caBundle:     issued.CAPEM,
		controlPlane: controlPlaneLeaf.Subject.CommonName,
		tenant:       enrollTenant,
	})
	registration := enrolOverMTLS(t, controlPlane, roots, cfg.Server.Host, nodeCert, addr)
	require.Equal(t, addr, registration.Host, "the registration does not record the advertised address")

	// The control plane dials the registration the enrolment wrote with a
	// node-link client credential its platform CA issues, not its listener
	// certificate, trusting only the CAs that sign fleet node certificates.
	nodeRoots := x509.NewCertPool()
	require.True(t, nodeRoots.AppendCertsFromPEM(issued.CAPEM))
	b, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration: registration,
		Backend:      nodeLinkBackend,
		Logger:       newTestLogger(t),
		TokenSource:  nodeLinkBearer{},
		ClientTLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{nodeLinkCredential(t, ca)},
			RootCAs:      nodeRoots,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.CloseAll() })
	spawnPromptStop(t, b)
}

// nodeLinkCredential has the control plane's certificate authority issue a
// node-link client credential: a client-authentication certificate carrying
// the control-plane extension.
func nodeLinkCredential(t *testing.T, ca xkmssdk.TrustedCA) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	csrPEM, err := xkmssdk.CreateCSRWithKey(&xkmssdk.TrustedCACertificateRequest{
		Subject: xkmssdk.TrustedCASubject{CommonName: nodeLinkControlPlane},
	}, key)
	require.NoError(t, err)
	leaf, err := ca.SignCSR(context.Background(), csrPEM, &xkmssdk.TrustedCASignOptions{
		ValidityDays:    1,
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtKeyUsage:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		ExtraExtensions: []pkix.Extension{fleet.NodeLinkControlPlaneExtension()},
		TenantID:        qrdbsdk.SystemTenantID,
	})
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: key, Leaf: leaf}
}
