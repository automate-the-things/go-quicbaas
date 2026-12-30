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

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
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
