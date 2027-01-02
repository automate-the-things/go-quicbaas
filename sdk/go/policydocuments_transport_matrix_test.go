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
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
	pkgservice "github.com/jeremyhahn/go-quicbaas/pkg/service"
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

// processUnitDocument is a process-unit policy with every field of the kind.
const processUnitDocument = `{"capabilities":["NET_BIND_SERVICE"],` +
	`"seccomp_profile":{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[{"names":["read","write"],"action":"SCMP_ACT_ALLOW"},` +
	`{"names":["clone"],"action":"SCMP_ACT_ALLOW","args":[{"index":0,"value":18446744073709551615,"op":"SCMP_CMP_EQ"}]}]},` +
	`"run_as_user":1000,"run_as_group":1000,"limits":{"cpu_millis":500,"memory_bytes":67108864,"pids":64},` +
	`"paths":[{"path":"/var/lib/unit","writable":true},{"path":"/etc/unit","writable":false}],` +
	`"network":"node","holds_processes":true}`

// policyDocumentStore keeps the documents in memory. It refuses a
// process-unit document outside the system tenant, as the policy engine does.
type policyDocumentStore struct {
	mu   sync.Mutex
	docs map[string]policy.Document
}

func (s *policyDocumentStore) Put(_ context.Context, tenant string, doc policy.Document) (policy.SignedDocument, error) {
	if doc.Kind == policy.KindProcessUnit && tenant != tenantctx.SystemTenantID {
		return policy.SignedDocument{}, fmt.Errorf("%w: only the system tenant may store it", policy.ErrInvalidSpec)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc.Tenant = tenant
	if s.docs == nil {
		s.docs = make(map[string]policy.Document)
	}
	s.docs[tenant+"/"+string(doc.Kind)+"/"+doc.Name] = doc
	return policy.SignedDocument{Document: doc, KeyID: "key-of-" + tenant}, nil
}

func (s *policyDocumentStore) Get(_ context.Context, tenant string, kind policy.Kind, name string) (policy.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, ok := s.docs[tenant+"/"+string(kind)+"/"+name]
	if !ok {
		return policy.Document{}, policy.ErrNotFound
	}
	return doc, nil
}

// policyDocumentServer serves one store to a caller of one tenant.
type policyDocumentServer struct {
	tenant string
	store  *policyDocumentStore
	tls    adminFactorTLS
}

// policyDocumentFacade is the embedded transport's service with policy
// documents only.
type policyDocumentFacade struct {
	pkgservice.QuicBaaS
	docs documents.Servicer
}

func (f policyDocumentFacade) PolicyDocuments() documents.Servicer { return f.docs }

func policyDocumentAnswer(doc policy.Document, keyID string) policydocuments.Document {
	return policydocuments.Document{
		Tenant: doc.Tenant, Kind: string(doc.Kind), Name: doc.Name, Version: doc.Version, Spec: doc.Spec, KeyID: keyID,
	}
}

// httpHandler answers the policy document routes in the form of the server's
// REST handlers, which build only under the rest tag.
func (s *policyDocumentServer) httpHandler(t *testing.T) http.Handler {
	t.Helper()
	answer := func(w http.ResponseWriter, doc policy.Document, keyID string, err error) {
		switch {
		case stderrors.Is(err, policy.ErrNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(policyDocumentAnswer(doc, keyID)); err != nil {
			t.Errorf("encode answer: %v", err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/policy-documents/{kind}/{name}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Version uint64          `json:"version"`
			Spec    json.RawMessage `json:"spec"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sd, err := s.store.Put(r.Context(), s.tenant, policy.Document{
			Kind: policy.Kind(r.PathValue("kind")), Name: r.PathValue("name"), Version: body.Version, Spec: body.Spec,
		})
		answer(w, sd.Document, sd.KeyID, err)
	})
	mux.HandleFunc("GET /api/v1/policy-documents/{kind}/{name}", func(w http.ResponseWriter, r *http.Request) {
		doc, err := s.store.Get(r.Context(), s.tenant, policy.Kind(r.PathValue("kind")), r.PathValue("name"))
		answer(w, doc, "", err)
	})
	return mux
}

// serveGRPC serves the server's own gRPC policy document service on listener.
func (s *policyDocumentServer) serveGRPC(t *testing.T, listener net.Listener) {
	t.Helper()
	server := grpclib.NewServer(
		grpclib.Creds(credentials.NewTLS(s.tls.server(nil))),
		grpclib.UnaryInterceptor(func(ctx context.Context, req any, _ *grpclib.UnaryServerInfo, handler grpclib.UnaryHandler) (any, error) {
			return handler(tenantctx.WithTenant(ctx, s.tenant), req)
		}),
	)
	pb.RegisterPolicyDocumentServiceServer(server, grpcapi.NewPolicyDocumentServer(s.store, nil))
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("grpc serve: %v", err)
		}
	})
}

// mcpServer answers the policy document tools in the form of the server's
// tool registry, which builds only under the mcp tag.
func (s *policyDocumentServer) mcpServer() *mcpserver.MCPServer {
	answer := func(doc policy.Document, keyID string, err error) (*mcpgo.CallToolResult, error) {
		if err != nil {
			return mcpgo.NewToolResultError(err.Error()), nil
		}
		out, err := json.Marshal(policyDocumentAnswer(doc, keyID))
		if err != nil {
			return nil, err
		}
		return mcpgo.NewToolResultText(string(out)), nil
	}
	server := mcpserver.NewMCPServer("policy-documents", "1.0.0")
	server.AddTool(mcpgo.NewTool("quicbaas_policy_documents_put"), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		version, err := strconv.ParseUint(req.GetString("version", ""), 10, 64)
		if err != nil {
			return mcpgo.NewToolResultError(err.Error()), nil
		}
		sd, err := s.store.Put(ctx, s.tenant, policy.Document{
			Kind: policy.Kind(req.GetString("kind", "")), Name: req.GetString("name", ""),
			Version: version, Spec: json.RawMessage(req.GetString("spec", "")),
		})
		return answer(sd.Document, sd.KeyID, err)
	})
	server.AddTool(mcpgo.NewTool("quicbaas_policy_documents_get"), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		doc, err := s.store.Get(ctx, s.tenant, policy.Kind(req.GetString("kind", "")), req.GetString("name", ""))
		return answer(doc, "", err)
	})
	return server
}

// policyDocumentTransports opens each transport against a real listener of
// its protocol.
var policyDocumentTransports = map[string]func(*testing.T, *policyDocumentServer) (transport.Transport, error){
	"embedded": func(_ *testing.T, s *policyDocumentServer) (transport.Transport, error) {
		return embedded.New(policyDocumentFacade{docs: s.store})
	},
	"rest": func(t *testing.T, s *policyDocumentServer) (transport.Transport, error) {
		server := httptest.NewServer(s.httpHandler(t))
		t.Cleanup(server.Close)
		return rest.New(&transport.Config{Address: server.URL, Timeout: 5 * time.Second})
	},
	"quic": func(t *testing.T, s *policyDocumentServer) (transport.Transport, error) {
		conn, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		server := &http3.Server{TLSConfig: s.tls.server([]string{"h3"}), Handler: s.httpHandler(t)}
		served := make(chan error, 1)
		go func() { served <- server.Serve(conn) }()
		t.Cleanup(func() {
			if err := server.Close(); err != nil {
				t.Errorf("close http3 server: %v", err)
			}
			if err := conn.Close(); err != nil && !stderrors.Is(err, net.ErrClosed) {
				t.Errorf("close udp listener: %v", err)
			}
			<-served
		})
		return quic.New(&transport.Config{Address: conn.LocalAddr().String(), Timeout: 5 * time.Second, TLSConfig: s.tls.client()})
	},
	"grpc": func(t *testing.T, s *policyDocumentServer) (transport.Transport, error) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		s.serveGRPC(t, listener)
		return grpc.New(&transport.Config{Address: listener.Addr().String(), Timeout: 5 * time.Second, TLSConfig: s.tls.client()})
	},
	"unix": func(t *testing.T, s *policyDocumentServer) (transport.Transport, error) {
		// t.TempDir paths can exceed the limit of a socket's path.
		dir, err := os.MkdirTemp("", "pd")
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Errorf("remove socket dir: %v", err)
			}
		})
		socket := filepath.Join(dir, "qb.sock")
		listener, err := net.Listen("unix", socket)
		if err != nil {
			return nil, err
		}
		s.serveGRPC(t, listener)
		return unix.New(&transport.Config{Address: socket, Timeout: 5 * time.Second, TLSConfig: s.tls.client()})
	},
	"mcp": func(t *testing.T, s *policyDocumentServer) (transport.Transport, error) {
		server := servertest.NewTestStreamableHTTPServer(s.mcpServer())
		t.Cleanup(server.Close)
		return mcp.New(&transport.Config{Address: server.URL, Timeout: 5 * time.Second})
	},
}

func openPolicyDocuments(t *testing.T, name, tenant string, store *policyDocumentStore) policydocuments.Client {
	t.Helper()
	tr, err := policyDocumentTransports[name](t, &policyDocumentServer{tenant: tenant, store: store, tls: newAdminFactorTLS(t)})
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	t.Cleanup(func() { closeFIDO2Transport(t, tr) })
	return policydocuments.NewClient(tr)
}

// specValue decodes a spec with its numbers as written: MCP may reorder the
// fields of an object, and no transport may round a number.
func specValue(t *testing.T, spec json.RawMessage) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode spec %q: %v", spec, err)
	}
	return v
}

// TestPolicyDocumentTransportMatrix_ProcessUnit puts and gets a process-unit
// document over every transport: each carries it unchanged, and each carries
// the refusal of a document outside the system tenant.
func TestPolicyDocumentTransportMatrix_ProcessUnit(t *testing.T) {
	const kind, name = "process-unit", "agent"
	put := &policydocuments.PutRequest{Kind: kind, Name: name, Version: 7, Spec: json.RawMessage(processUnitDocument)}
	check := func(t *testing.T, op string, got *policydocuments.Document, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		if got.Tenant != tenantctx.SystemTenantID || got.Kind != kind || got.Name != name || got.Version != 7 {
			t.Errorf("%s = %s/%s/%s version %d, want %s/%s/%s version 7",
				op, got.Tenant, got.Kind, got.Name, got.Version, tenantctx.SystemTenantID, kind, name)
		}
		if !reflect.DeepEqual(specValue(t, got.Spec), specValue(t, json.RawMessage(processUnitDocument))) {
			t.Errorf("%s spec = %s, want %s", op, got.Spec, processUnitDocument)
		}
	}
	for transportName := range policyDocumentTransports {
		t.Run(transportName, func(t *testing.T) {
			store := &policyDocumentStore{}

			system := tenantctx.WithSystem(context.Background())
			client := openPolicyDocuments(t, transportName, tenantctx.SystemTenantID, store)
			got, err := client.Put(system, put)
			check(t, "Put", got, err)
			if err == nil && got.KeyID != "key-of-"+tenantctx.SystemTenantID {
				t.Errorf("Put key id = %q", got.KeyID)
			}
			got, err = client.Get(system, &policydocuments.GetRequest{Kind: kind, Name: name})
			check(t, "Get", got, err)

			tenant := tenantctx.WithTenant(context.Background(), "acme")
			other := openPolicyDocuments(t, transportName, "acme", store)
			if _, err := other.Put(tenant, put); err == nil {
				t.Error("a tenant stored a process-unit document")
			}
			if _, err := other.Get(tenant, &policydocuments.GetRequest{Kind: kind, Name: name}); err == nil {
				t.Error("a tenant read a process-unit document")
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

// EnsureKey implements documents.KeyProvisioner: the key is there from the
// start.
func (k matrixKey) EnsureKey(context.Context, string) error { return nil }

// matrixStores gives each tenant its own key-value store in memory.
type matrixStores struct {
	mu     sync.Mutex
	stores map[string]qrdbsdk.KVStore
}

func (r *matrixStores) Resolve(_ context.Context, tenant string) (qrdbsdk.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kv, ok := r.stores[tenant]
	if !ok {
		kv = qrdbsdk.NewMemoryKVStore()
		r.stores[tenant] = kv
	}
	return kv, nil
}

// matrixDocuments serves the documents service of the server, over the policy
// store and the engine every daemon holds. Only the key and the key-value
// stores below them are the test's.
type matrixDocuments struct {
	documents.Servicer
	stores *matrixStores
}

func newMatrixDocuments(t *testing.T) *matrixDocuments {
	t.Helper()
	key := matrixKey("matrix-policy-key-0123456789abcd")
	engine, err := kinds.New(key)
	if err != nil {
		t.Fatal(err)
	}
	stores := &matrixStores{stores: map[string]qrdbsdk.KVStore{}}
	store, err := policy.NewStore(stores, engine)
	if err != nil {
		t.Fatal(err)
	}
	service, err := documents.New(store, key, key)
	if err != nil {
		t.Fatal(err)
	}
	return &matrixDocuments{Servicer: service, stores: stores}
}

const matrixTenant = "acme"

// changeStored puts to in place of from in the stored bytes of a document.
func (d *matrixDocuments) changeStored(t *testing.T, kind policy.Kind, name, from, to string) {
	t.Helper()
	ctx := context.Background()
	kv, err := d.stores.Resolve(ctx, matrixTenant)
	if err != nil {
		t.Fatal(err)
	}
	key := "policy/" + string(kind) + "/" + name
	stored, err := kv.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(stored, []byte(from), []byte(to), 1)
	if bytes.Equal(changed, stored) {
		t.Fatalf("the stored document does not hold %s: %s", from, stored)
	}
	if err := kv.Put(ctx, key, changed); err != nil {
		t.Fatal(err)
	}
}

// httpHandler serves the policy document routes REST and QUIC share.
func (d *matrixDocuments) httpHandler() http.Handler {
	answer := func(w http.ResponseWriter, doc policy.Document, keyID string, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(policyDocumentAnswer(doc, keyID))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/policy-documents/{kind}/{name}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Version uint64          `json:"version"`
			Spec    json.RawMessage `json:"spec"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			answer(w, policy.Document{}, "", err)
			return
		}
		sd, err := d.Put(r.Context(), matrixTenant, policy.Document{
			Kind: policy.Kind(r.PathValue("kind")), Name: r.PathValue("name"), Version: body.Version, Spec: body.Spec,
		})
		answer(w, sd.Document, sd.KeyID, err)
	})
	mux.HandleFunc("GET /api/v1/policy-documents/{kind}/{name}", func(w http.ResponseWriter, r *http.Request) {
		doc, err := d.Get(r.Context(), matrixTenant, policy.Kind(r.PathValue("kind")), r.PathValue("name"))
		answer(w, doc, "", err)
	})
	return mux
}

// mcpServer serves the two policy document tools.
func (d *matrixDocuments) mcpServer() *mcpserver.MCPServer {
	answer := func(doc policy.Document, keyID string, err error) (*mcpgo.CallToolResult, error) {
		if err != nil {
			refusal := mcpgo.NewToolResultError(err.Error())
			refusal.StructuredContent = map[string]any{"code": mcp.MCPInvalidInput}
			return refusal, nil
		}
		raw, err := json.Marshal(policyDocumentAnswer(doc, keyID))
		if err != nil {
			return nil, err
		}
		return mcpgo.NewToolResultText(string(raw)), nil
	}
	srv := mcpserver.NewMCPServer("policy-documents", "1.0.0")
	srv.AddTool(mcpgo.NewTool("quicbaas_policy_documents_put"), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		version, err := strconv.ParseUint(req.GetString("version", ""), 10, 64)
		if err != nil {
			return answer(policy.Document{}, "", err)
		}
		sd, err := d.Put(ctx, matrixTenant, policy.Document{
			Kind: policy.Kind(req.GetString("kind", "")), Name: req.GetString("name", ""), Version: version,
			Spec: json.RawMessage(req.GetString("spec", "")),
		})
		return answer(sd.Document, sd.KeyID, err)
	})
	srv.AddTool(mcpgo.NewTool("quicbaas_policy_documents_get"), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		doc, err := d.Get(ctx, matrixTenant, policy.Kind(req.GetString("kind", "")), req.GetString("name", ""))
		return answer(doc, "", err)
	})
	return srv
}

// serveGRPC serves the daemon's own policy document server on lis; gRPC and
// the Unix socket share it.
func (d *matrixDocuments) serveGRPC(t *testing.T, lis net.Listener, serverTLS *tls.Config) {
	t.Helper()
	srv := grpclib.NewServer(grpclib.Creds(credentials.NewTLS(serverTLS)),
		grpclib.UnaryInterceptor(func(ctx context.Context, req any, _ *grpclib.UnaryServerInfo, h grpclib.UnaryHandler) (any, error) {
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

// matrixTransports answers one connected transport of each sort, and the
// documents service behind each.
func matrixTransports(t *testing.T) (map[string]transport.Transport, map[string]*matrixDocuments) {
	t.Helper()
	keys := newAdminFactorTLS(t)
	serverTLS, clientTLS := keys.server(nil), keys.client()
	config := func(address string, tlsConfig *tls.Config) *transport.Config {
		return &transport.Config{Address: address, Timeout: 5 * time.Second, TLSConfig: tlsConfig}
	}
	out, services := map[string]transport.Transport{}, map[string]*matrixDocuments{}
	serve := func(name string) *matrixDocuments {
		t.Helper()
		services[name] = newMatrixDocuments(t)
		return services[name]
	}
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

	restServer := httptest.NewServer(serve("rest").httpHandler())
	t.Cleanup(restServer.Close)
	restTransport, err := rest.New(config(restServer.URL, nil))
	add("rest", restTransport, err)

	quicTransport, err := quic.New(config(serve("quic").serveHTTP3(t, serverTLS), clientTLS))
	add("quic", quicTransport, err)

	tcp := listen("tcp", "127.0.0.1:0")
	serve("grpc").serveGRPC(t, tcp, serverTLS)
	grpcTransport, err := grpc.New(config(tcp.Addr().String(), clientTLS))
	add("grpc", grpcTransport, err)

	// A socket path must stay within 107 bytes, so its name is short.
	socket := filepath.Join(t.TempDir(), "s.sock")
	serve("unix").serveGRPC(t, listen("unix", socket), serverTLS)
	unixTransport, err := unix.New(config(socket, clientTLS))
	add("unix", unixTransport, err)

	mcpServer := servertest.NewTestStreamableHTTPServer(serve("mcp").mcpServer())
	t.Cleanup(mcpServer.Close)
	mcpTransport, err := mcp.New(config(mcpServer.URL, nil))
	add("mcp", mcpTransport, err)

	embeddedTransport, err := embedded.New(policyDocumentFacade{docs: serve("embedded")})
	add("embedded", embeddedTransport, err)
	return out, services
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
	transports, _ := matrixTransports(t)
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

// TestPolicyDocumentTransportMatrix_StoredBytesChanged: a document whose bytes
// were changed in the store is refused on every transport. The changed
// document is well formed and its spec is valid, so only its signature can
// refuse it.
func TestPolicyDocumentTransportMatrix_StoredBytesChanged(t *testing.T) {
	const kind, name = policy.KindPluginAdmission, "default"
	transports, services := matrixTransports(t)
	if len(transports) != 6 {
		t.Fatalf("%d transports, want 6", len(transports))
	}
	for transportName, tr := range transports {
		t.Run(transportName, func(t *testing.T) {
			ctx := tenantctx.WithTenant(context.Background(), matrixTenant)
			client := policydocuments.NewClient(tr)
			if _, err := client.Put(ctx, &policydocuments.PutRequest{
				Kind: string(kind), Name: name, Version: 1, Spec: json.RawMessage(`{"provenance":{"level":2}}`),
			}); err != nil {
				t.Fatalf("put: %v", err)
			}
			get := &policydocuments.GetRequest{Kind: string(kind), Name: name}
			if _, err := client.Get(ctx, get); err != nil {
				t.Fatalf("get before the change: %v", err)
			}

			services[transportName].changeStored(t, kind, name, `"level":2`, `"level":0`)

			got, err := client.Get(ctx, get)
			if err == nil {
				t.Fatalf("get answered the changed document: %s", got.Spec)
			}
			if errors.IsNotFound(err) {
				t.Errorf("get = %v, want a refusal, not an absent document", err)
			}
			if _, err := services[transportName].Get(ctx, matrixTenant, kind, name); !stderrors.Is(err, policy.ErrBadSignature) {
				t.Errorf("the service refused with %v, want ErrBadSignature", err)
			}
		})
	}
}
