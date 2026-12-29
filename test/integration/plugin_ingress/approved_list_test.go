//go:build integration

package plugin_ingress

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/agentkinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginingress"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginingress/approval"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/workloadnetwork"
)

// tenantKey stands for the system tenant's go-xkms key. Once retired is set
// nothing it signed verifies.
type tenantKey struct {
	priv    ed25519.PrivateKey
	retired atomic.Bool
}

func (k *tenantKey) EnsureKey(context.Context, string) error { return nil }

func (k *tenantKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	return "system-key", ed25519.Sign(k.priv, payload), nil
}

func (k *tenantKey) Verify(_ context.Context, _, _ string, payload, sig []byte) error {
	if k.retired.Load() || !ed25519.Verify(k.priv.Public().(ed25519.PublicKey), payload, sig) {
		return errors.New("signature does not match")
	}
	return nil
}

type tenantStores struct {
	mu sync.Mutex
	kv map[string]qrdbsdk.KVStore
}

func (s *tenantStores) Resolve(_ context.Context, tenant string) (qrdbsdk.KVStore, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kv[tenant] == nil {
		s.kv[tenant] = qrdbsdk.NewMemoryKVStore()
	}
	return s.kv[tenant], nil
}

type auditTrail struct{ refused []approval.Refusal }

func (a *auditTrail) RecordRefusal(_ context.Context, r approval.Refusal) error {
	a.refused = append(a.refused, r)
	return nil
}

func freeEndpoint(t *testing.T, p pluginingress.Protocol) pluginingress.Endpoint {
	t.Helper()
	var addr net.Addr
	if p == pluginingress.TCP {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr = l.Addr()
		_ = l.Close()
	} else {
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr = c.LocalAddr()
		_ = c.Close()
	}
	return pluginingress.Endpoint{Addr: netip.MustParseAddrPort(addr.String()), Protocol: p}
}

// TestListenerOpensOnlyTheSignedApprovedList drives slice approved-list through
// the policy document service and its store, with every policy kind
// registered: a listed TCP and UDP port answer with the client's address; an
// unlisted port is refused with a typed error and an audit record and accepts
// nothing, until a wider list is approved; and a document that stops verifying
// leaves no port open.
func TestListenerOpensOnlyTheSignedApprovedList(t *testing.T) {
	ctx := context.Background()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	key := &tenantKey{priv: priv}
	engine, err := agentkinds.NewEngine(key)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	store, err := policy.NewStore(&tenantStores{kv: map[string]qrdbsdk.KVStore{}}, engine)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	docs, err := documents.New(store, key, key)
	if err != nil {
		t.Fatalf("documents.New: %v", err)
	}
	h := &handler{}
	host, err := pluginingress.New(h, pluginingress.Config{})
	if err != nil {
		t.Fatalf("pluginingress.New: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	trail := &auditTrail{}
	gate, err := approval.New(approval.Config{
		Host: host, Docs: docs, Auditor: trail, Document: "ext.example.echo",
		Unit: workloadnetwork.Unit{Tenant: "system", Labels: map[string]string{"app": "echo"}, Namespace: "default"},
	})
	if err != nil {
		t.Fatalf("approval.New: %v", err)
	}

	tcp, udp, extra := freeEndpoint(t, pluginingress.TCP), freeEndpoint(t, pluginingress.UDP), freeEndpoint(t, pluginingress.TCP)
	approve := func(version uint64, more string) {
		t.Helper()
		_, err := docs.Put(ctx, "system", policy.Document{
			Kind: policy.KindWorkloadNetwork, Name: "ext.example.echo", Version: version,
			Spec: json.RawMessage(fmt.Sprintf(`{"selector":{"matchLabels":{"app":"echo"}},"ingress":[{"peers":[{"cidr":"0.0.0.0/0"}],"ports":[{"port":%d},{"protocol":"UDP","port":%d}%s]}]}`,
				tcp.Addr.Port(), udp.Addr.Port(), more)),
		})
		if err != nil {
			t.Fatalf("approve version %d: %v", version, err)
		}
	}
	answers := func() {
		t.Helper()
		tcpClient, got, err := roundTripTCP(tcp.Addr, "tcp")
		if err != nil || got != "tcp" {
			t.Fatalf("approved TCP port: %q, %v", got, err)
		}
		udpClient, got, err := roundTripUDP(udp.Addr, "udp")
		if err != nil || got != "udp" {
			t.Fatalf("approved UDP port: %q, %v", got, err)
		}
		clients, _ := h.seen()
		if n := len(clients); n < 2 || clients[n-2] != tcpClient || clients[n-1] != udpClient {
			t.Fatalf("handler saw clients %v, want the last two %s and %s", clients, tcpClient, udpClient)
		}
	}

	approve(1, "")
	wider := []pluginingress.Endpoint{tcp, udp, extra}
	err = gate.Apply(ctx, wider)
	var refused *approval.RefusedError
	if !errors.As(err, &refused) || !errors.Is(err, approval.ErrNotApproved) || refused.Endpoint != extra {
		t.Fatalf("Apply with an unlisted port: %v, want a RefusedError for %s", err, extra)
	}
	if len(trail.refused) != 1 || trail.refused[0] != refused.Refusal {
		t.Fatalf("audit trail %+v, want the one refusal %+v", trail.refused, refused.Refusal)
	}
	if _, _, err := roundTripTCP(extra.Addr, "x"); err == nil {
		t.Fatal("the unlisted port answered")
	}
	answers()

	approve(2, fmt.Sprintf(`,{"port":%d}`, extra.Addr.Port()))
	if err := gate.Apply(ctx, wider); err != nil {
		t.Fatalf("Apply once the wider list is approved: %v", err)
	}
	if _, got, err := roundTripTCP(extra.Addr, "extra"); err != nil || got != "extra" {
		t.Fatalf("newly approved port: %q, %v", got, err)
	}
	answers()

	key.retired.Store(true)
	if err := gate.Apply(ctx, wider); !errors.Is(err, approval.ErrNotApproved) || !errors.Is(err, policy.ErrBadSignature) {
		t.Fatalf("Apply of a list that does not verify: %v, want ErrNotApproved and ErrBadSignature", err)
	}
	if open := host.Endpoints(); len(open) != 0 {
		t.Fatalf("endpoints %v open under a list that does not verify", open)
	}
	if _, _, err := roundTripTCP(tcp.Addr, "x"); err == nil {
		t.Fatal("the TCP port answered under a list that does not verify")
	}
	if _, _, err := roundTripUDP(udp.Addr, "x"); err == nil {
		t.Fatal("the UDP port answered under a list that does not verify")
	}
}
