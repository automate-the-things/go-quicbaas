//go:build !integration

package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/descriptor"
	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// TestSDLCTransactor_SingleNodeReturnsOneInstance: every store of a
// single-node server writes through one arbiter, or two of them could each
// win the same contested key.
func TestSDLCTransactor_SingleNodeReturnsOneInstance(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	s := standaloneServer(t, node, config.ServerModeStandalone)
	first, err := s.sdlcTransactor(node.Client())
	if err != nil {
		t.Fatalf("sdlcTransactor() error = %v", err)
	}
	second, err := s.sdlcTransactor(node.Client())
	if err != nil {
		t.Fatalf("sdlcTransactor() error = %v", err)
	}
	if first != second {
		t.Fatal("two calls for one shard client returned two arbiters")
	}
}

// TestSDLCTransactor_StandaloneCommitsWholeBranch: on a real standalone
// node a guarded transaction of several keys commits whole, and one whose
// compare fails writes none of them.
func TestSDLCTransactor_StandaloneCommitsWholeBranch(t *testing.T) {
	for name, build := range map[string]func(*testing.T) *qrdbnode.Node{
		"memory": func(t *testing.T) *qrdbnode.Node { return buildMemoryStandaloneNode(t) },
		"pebble": buildPebbleStandaloneNode,
	} {
		t.Run(name, func(t *testing.T) {
			node := build(t)
			t.Cleanup(func() { closeBindingTestNode(t, node) })
			tx, err := standaloneServer(t, node, config.ServerModeStandalone).sdlcTransactor(node.Client())
			if err != nil {
				t.Fatalf("sdlcTransactor() error = %v", err)
			}
			ctx := context.Background()
			create := func(guard string, keys ...string) bool {
				t.Helper()
				req := &transport.TransactionRequest{Compares: []transport.Compare{{
					Key: []byte(guard), Target: transport.CompareCreateRevision, Result: transport.CompareEqual,
				}}}
				for _, k := range keys {
					req.SuccessOps = append(req.SuccessOps, transport.Op{Type: transport.OpPut, Key: []byte(k), Value: []byte("v")})
				}
				resp, err := tx.ExecuteTransaction(ctx, req)
				if err != nil {
					t.Fatalf("ExecuteTransaction() error = %v", err)
				}
				return resp.Succeeded
			}
			const a, b, c = "__sys:descriptor/test/a", "__sys:descriptor/test/b", "__sys:descriptor/test/c"
			if !create(a, a, b) {
				t.Fatal("the first transaction did not commit")
			}
			for _, k := range []string{a, b} {
				if v, err := node.Client().KV().Get(ctx, k); err != nil || string(v) != "v" {
					t.Fatalf("Get(%q) = %q, %v; want the committed value", k, v, err)
				}
			}
			if create(a, c) {
				t.Fatal("a transaction on a taken key committed")
			}
			var missing *transport.KeyNotFoundError
			if _, err := node.Client().KV().Get(ctx, c); !errors.As(err, &missing) {
				t.Fatalf("Get(%q) error = %v, want not found", c, err)
			}
		})
	}
}

// plainVerifier takes an envelope's payload as verified.
type plainVerifier struct{}

func (plainVerifier) Verify(_ context.Context, _ string, env *provenance.Envelope) ([]byte, error) {
	return env.Payload, nil
}

// TestDescriptorSet_StandaloneStoresTheSet: a descriptor set applied through
// the server's arbiter on a real standalone node is stored, read back,
// changed and pruned.
func TestDescriptorSet_StandaloneStoresTheSet(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	tx, err := standaloneServer(t, node, config.ServerModeStandalone).sdlcTransactor(node.Client())
	if err != nil {
		t.Fatalf("sdlcTransactor() error = %v", err)
	}
	guard, err := cas.NewWriter(tx, node.Client().KV(), nil)
	if err != nil {
		t.Fatalf("NewWriter() error = %v", err)
	}
	store, err := descriptor.NewKVStore(guard, serviceplane.QRDBReader(node.Client().KV()))
	if err != nil {
		t.Fatalf("NewKVStore() error = %v", err)
	}
	reg, err := descriptor.NewRegistry(&descriptor.TypedKind[struct {
		Size int `json:"size"`
	}]{Version: "test.example/v1", KindName: "Widget", WriterClass: descriptor.ClassDescriptor})
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	app := &descriptor.Applier{Registry: reg, Store: store, Verifier: plainVerifier{}}
	widget := func(name, size string) *provenance.Envelope {
		return &provenance.Envelope{Payload: []byte(`{"apiVersion":"test.example/v1","kind":"Widget","metadata":{"name":"` + name + `"},"spec":{"size":` + size + `}}`)}
	}
	ctx := context.Background()
	for _, docs := range [][]*provenance.Envelope{{widget("a", "1"), widget("b", "1")}, {widget("a", "2")}} {
		if _, err := app.Apply(ctx, "t1", "", docs, true); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
	}
	objs, err := store.List(ctx, "t1")
	if err != nil || len(objs) != 2 {
		t.Fatalf("List() = %d objects, %v; want 2", len(objs), err)
	}
	if a, b := objs[0], objs[1]; a.Deleting || !strings.Contains(string(a.Document), `"size":2`) || !b.Deleting || b.Generation != 2 {
		t.Fatalf("stored a = %+v, b = %+v; want a changed and b marked deleting at generation 2", a, b)
	}
}
