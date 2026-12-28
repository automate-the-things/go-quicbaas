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
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	stderrors "errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
	"github.com/quic-go/quic-go/http3"
	googlegrpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/grpc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/unix"
)

// TestPolicyDocumentTransportSupportMatrix pins that every transport carries
// the policy documents service: each declares policydocuments.CapableTransport
// and the client never refuses it as Unimplemented.
func TestPolicyDocumentTransportSupportMatrix(t *testing.T) {
	cases := []struct {
		name string
		tr   transport.Transport
	}{
		{"rest", &rest.Transport{}},
		{"quic", &quic.Transport{}},
		{"grpc", &grpc.Transport{}},
		{"unix", &unix.Transport{}},
		{"mcp", &mcp.Transport{}},
		{"embedded", &embedded.Transport{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capable, declared := tc.tr.(policydocuments.CapableTransport)
			if !declared || !capable.SupportsPolicyDocuments() {
				t.Fatalf("transport %q does not carry the policy documents service", tc.name)
			}
			// An empty kind is refused by the client before any traffic.
			_, err := policydocuments.NewClient(tc.tr).Get(context.Background(), &policydocuments.GetRequest{Name: "n"})
			if errors.IsUnimplemented(err) {
				t.Fatalf("transport %q is refused as unwired: %v", tc.name, err)
			}
			if !errors.IsInvalidInput(err) {
				t.Fatalf("transport %q: an empty kind = %v, want InvalidInput", tc.name, err)
			}
		})
	}
}

// matrixKey stands in for go-xkms, which signs and verifies in a daemon.
type matrixKey []byte

func (k matrixKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, k)
	m.Write(payload)
	return "matrix", m.Sum(nil), nil
}

func (k matrixKey) Verify(ctx context.Context, tenant, _ string, payload, sig []byte) error {
	if _, want, err := k.Sign(ctx, tenant, payload); err != nil || !hmac.Equal(want, sig) {
		return stderrors.New("matrix: the signature does not verify")
	}
	return nil
}

// matrixDocuments is a documents service that keeps its documents in memory
// and admits them through the engine every daemon holds.
type matrixDocuments struct {
	key    matrixKey
	engine *policy.Engine
	mu     sync.Mutex
	stored map[policy.Kind]policy.Document
}

func newMatrixDocuments(t *testing.T) *matrixDocuments {
	t.Helper()
	key := matrixKey("matrix-policy-key-0123456789abcd")
	engine, err := kinds.New(key)
	if err != nil {
		t.Fatal(err)
	}
	return &matrixDocuments{key: key, engine: engine, stored: map[policy.Kind]policy.Document{}}
}

func (d *matrixDocuments) Put(ctx context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	doc.Tenant = tenant
	sd, err := policy.Sign(ctx, d.key, doc)
	if err != nil {
		return policy.SignedDocument{}, err
	}
	if _, err := d.engine.Load(ctx, tenant, sd); err != nil {
		return policy.SignedDocument{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stored[doc.Kind] = doc
	return sd, nil
}

func (d *matrixDocuments) Get(_ context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	doc, ok := d.stored[kind]
	if !ok || doc.Tenant != tenant || doc.Name != name {
		return policy.Document{}, policy.ErrNotFound
	}
	return doc, nil
}

const matrixTenant = "acme"

type matrixAnswer struct {
	Tenant  string          `json:"tenant"`
	Kind    policy.Kind     `json:"kind"`
	Name    string          `json:"name"`
	Version uint64          `json:"version"`
	Spec    json.RawMessage `json:"spec"`
	KeyID   string          `json:"key_id,omitempty"`
}

func newMatrixAnswer(d policy.Document, keyID string) matrixAnswer {
	return matrixAnswer{Tenant: d.Tenant, Kind: d.Kind, Name: d.Name, Version: d.Version, Spec: d.Spec, KeyID: keyID}
}

// httpHandler serves the policy document routes REST and QUIC share.
func (d *matrixDocuments) httpHandler() http.Handler {
	answer := func(w http.ResponseWriter, out matrixAnswer, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/policy-documents/{kind}/{name}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Version uint64          `json:"version"`
			Spec    json.RawMessage `json:"spec"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			answer(w, matrixAnswer{}, err)
			return
		}
		sd, err := d.Put(r.Context(), matrixTenant, policy.Document{
			Kind: policy.Kind(r.PathValue("kind")), Name: r.PathValue("name"), Version: body.Version, Spec: body.Spec,
		})
		answer(w, newMatrixAnswer(sd.Document, sd.KeyID), err)
	})
	mux.HandleFunc("GET /api/v1/policy-documents/{kind}/{name}", func(w http.ResponseWriter, r *http.Request) {
		doc, err := d.Get(r.Context(), matrixTenant, policy.Kind(r.PathValue("kind")), r.PathValue("name"))
		answer(w, newMatrixAnswer(doc, ""), err)
	})
	return mux
}

// mcpServer serves the two policy document tools.
func (d *matrixDocuments) mcpServer() *mcpserver.MCPServer {
	answer := func(out matrixAnswer, err error) (*mcpgo.CallToolResult, error) {
		if err != nil {
			refusal := mcpgo.NewToolResultError(err.Error())
			refusal.StructuredContent = map[string]any{"code": mcp.MCPInvalidInput}
			return refusal, nil
		}
		raw, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		return mcpgo.NewToolResultText(string(raw)), nil
	}
	srv := mcpserver.NewMCPServer("policy-documents", "1.0.0")
	srv.AddTool(mcpgo.NewTool("quicbaas_policy_documents_put"), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		version, err := strconv.ParseUint(req.GetString("version", ""), 10, 64)
		if err != nil {
			return answer(matrixAnswer{}, err)
		}
		sd, err := d.Put(ctx, matrixTenant, policy.Document{
			Kind: policy.Kind(req.GetString("kind", "")), Name: req.GetString("name", ""), Version: version,
			Spec: json.RawMessage(req.GetString("spec", "")),
		})
		return answer(newMatrixAnswer(sd.Document, sd.KeyID), err)
	})
	srv.AddTool(mcpgo.NewTool("quicbaas_policy_documents_get"), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		doc, err := d.Get(ctx, matrixTenant, policy.Kind(req.GetString("kind", "")), req.GetString("name", ""))
		return answer(newMatrixAnswer(doc, ""), err)
	})
	return srv
}

// serveGRPC serves the daemon's own policy document server on lis; gRPC and
// the Unix socket share it.
func (d *matrixDocuments) serveGRPC(t *testing.T, lis net.Listener, serverTLS *tls.Config) {
	t.Helper()
	srv := googlegrpc.NewServer(googlegrpc.Creds(credentials.NewTLS(serverTLS)),
		googlegrpc.UnaryInterceptor(func(ctx context.Context, req any, _ *googlegrpc.UnaryServerInfo, h googlegrpc.UnaryHandler) (any, error) {
			return h(tenantctx.WithTenant(ctx, matrixTenant), req)
		}))
	pb.RegisterPolicyDocumentServiceServer(srv, grpcapi.NewPolicyDocumentServer(d, nil))
	served := make(chan error, 1)
	go func() { served <- srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
}

// serveHTTP3 serves the REST routes over HTTP/3 and answers the address.
func (d *matrixDocuments) serveHTTP3(t *testing.T, serverTLS *tls.Config) string {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http3.Server{TLSConfig: http3.ConfigureTLSConfig(serverTLS), Handler: d.httpHandler()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(conn)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = conn.Close()
		<-done
	})
	return conn.LocalAddr().String()
}

// matrixFacade is an embedded platform that has only policy documents.
type matrixFacade struct {
	service.QuicBaaS
	docs documents.Servicer
}

func (f matrixFacade) PolicyDocuments() documents.Servicer { return f.docs }

func matrixTLS(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:        true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	server = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}},
	}
	return server, &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "localhost"}
}

// matrixTransports answers one connected transport of each sort, all of them
// in front of the same kind of documents service.
func matrixTransports(t *testing.T) map[string]transport.Transport {
	t.Helper()
	serverTLS, clientTLS := matrixTLS(t)
	config := func(address string, tlsConfig *tls.Config) *transport.Config {
		return &transport.Config{Address: address, Timeout: 5 * time.Second, TLSConfig: tlsConfig}
	}
	out := map[string]transport.Transport{}
	add := func(name string, tr transport.Transport, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Cleanup(func() { _ = tr.Close() })
		out[name] = tr
	}
	listen := func(network, address string) net.Listener {
		t.Helper()
		lis, err := net.Listen(network, address)
		if err != nil {
			t.Fatal(err)
		}
		return lis
	}

	restServer := httptest.NewServer(newMatrixDocuments(t).httpHandler())
	t.Cleanup(restServer.Close)
	restTransport, err := rest.New(config(restServer.URL, nil))
	add("rest", restTransport, err)

	quicTransport, err := quic.New(config(newMatrixDocuments(t).serveHTTP3(t, serverTLS), clientTLS))
	add("quic", quicTransport, err)

	tcp := listen("tcp", "127.0.0.1:0")
	newMatrixDocuments(t).serveGRPC(t, tcp, serverTLS)
	grpcTransport, err := grpc.New(config(tcp.Addr().String(), clientTLS))
	add("grpc", grpcTransport, err)

	// A socket path must stay within 107 bytes, so its name is short.
	socket := filepath.Join(t.TempDir(), "s.sock")
	newMatrixDocuments(t).serveGRPC(t, listen("unix", socket), serverTLS)
	unixTransport, err := unix.New(config(socket, clientTLS))
	add("unix", unixTransport, err)

	mcpServer := servertest.NewTestStreamableHTTPServer(newMatrixDocuments(t).mcpServer())
	t.Cleanup(mcpServer.Close)
	mcpTransport, err := mcp.New(config(mcpServer.URL, nil))
	add("mcp", mcpTransport, err)

	embeddedTransport, err := embedded.New(matrixFacade{docs: newMatrixDocuments(t)})
	add("embedded", embeddedTransport, err)
	return out
}

// TestPolicyDocumentTransportMatrix_Kinds puts and gets a document of a kind
// over every transport: the engine behind each holds the kind, the spec comes
// back as it was put, and a spec the kind refuses is an invalid input.
func TestPolicyDocumentTransportMatrix_Kinds(t *testing.T) {
	cases := []struct {
		kind, spec, refused string
	}{
		{
			"plugin-admission",
			`{"publishers":{"classes":["ours"]},"provenance":{"level":2},"sbom":"required","isolation":{"ours":"vm"}}`,
			`{"isolation":{"ours":"process"}}`,
		},
	}
	transports := matrixTransports(t)
	if len(transports) != 6 {
		t.Fatalf("%d transports, want 6", len(transports))
	}
	for _, tc := range cases {
		for name, tr := range transports {
			t.Run(tc.kind+"/"+name, func(t *testing.T) {
				ctx := tenantctx.WithTenant(context.Background(), matrixTenant)
				client := policydocuments.NewClient(tr)
				put, err := client.Put(ctx, &policydocuments.PutRequest{
					Kind: tc.kind, Name: "default", Version: 1, Spec: json.RawMessage(tc.spec),
				})
				if err != nil {
					t.Fatalf("put: %v", err)
				}
				got, err := client.Get(ctx, &policydocuments.GetRequest{Kind: tc.kind, Name: "default"})
				if err != nil {
					t.Fatalf("get: %v", err)
				}
				for verb, doc := range map[string]*policydocuments.Document{"put": put, "get": got} {
					if doc.Tenant != matrixTenant || doc.Kind != tc.kind || doc.Name != "default" || doc.Version != 1 {
						t.Errorf("%s = %+v", verb, doc)
					}
					var have, want any
					if json.Unmarshal(doc.Spec, &have) != nil || json.Unmarshal([]byte(tc.spec), &want) != nil || !reflect.DeepEqual(have, want) {
						t.Errorf("%s: spec = %s, want %s", verb, doc.Spec, tc.spec)
					}
				}
				_, err = client.Put(ctx, &policydocuments.PutRequest{
					Kind: tc.kind, Name: "default", Version: 2, Spec: json.RawMessage(tc.refused),
				})
				if !errors.IsInvalidInput(err) {
					t.Errorf("put of %s: err = %v, want InvalidInput", tc.refused, err)
				}
			})
		}
	}
}
