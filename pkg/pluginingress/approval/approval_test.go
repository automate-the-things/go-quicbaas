package approval

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginingress"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/workloadnetwork"
)

const document = "ext.example.dns"

var unit = workloadnetwork.Unit{Tenant: "system", Labels: map[string]string{"app": "dns"}, Namespace: "default"}

// keys signs and verifies as the tenant key does; once retired is set no
// signature it made verifies.
type keys struct {
	priv    ed25519.PrivateKey
	retired bool
}

func (k *keys) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	return "k1", ed25519.Sign(k.priv, payload), nil
}

func (k *keys) Verify(_ context.Context, _, _ string, payload, sig []byte) error {
	if k.retired || !ed25519.Verify(k.priv.Public().(ed25519.PublicKey), payload, sig) {
		return errors.New("signature does not match")
	}
	return nil
}

type stores struct {
	mu sync.Mutex
	kv map[string]qrdbsdk.KVStore
}

func (s *stores) Resolve(_ context.Context, tenant string) (qrdbsdk.KVStore, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kv[tenant] == nil {
		s.kv[tenant] = qrdbsdk.NewMemoryKVStore()
	}
	return s.kv[tenant], nil
}

type auditor struct {
	refusals []Refusal
	ctxErr   error
	err      error
}

func (a *auditor) RecordRefusal(ctx context.Context, r Refusal) error {
	a.refusals = append(a.refusals, r)
	a.ctxErr = ctx.Err()
	return a.err
}

type noHandler struct{}

func (noHandler) HandleConn(context.Context, *pluginingress.Conn) error         { return nil }
func (noHandler) HandleDatagram(context.Context, *pluginingress.Datagram) error { return nil }

type fixture struct {
	gate  *Gate
	host  *pluginingress.Host
	keys  *keys
	store *policy.Store
	audit *auditor
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	f := &fixture{keys: &keys{priv: priv}, audit: &auditor{}}
	engine, err := policy.NewEngine(f.keys, workloadnetwork.Evaluator{})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	if f.store, err = policy.NewStore(&stores{kv: map[string]qrdbsdk.KVStore{}}, engine); err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if f.host, err = pluginingress.New(noHandler{}, pluginingress.Config{}); err != nil {
		t.Fatalf("pluginingress.New: %v", err)
	}
	t.Cleanup(func() { _ = f.host.Close() })
	if f.gate, err = New(Config{Host: f.host, Docs: f.store, Auditor: f.audit, Document: document, Unit: unit}); err != nil {
		t.Fatalf("New: %v", err)
	}
	return f
}

// approve stores the approved list for the endpoints' ports in tenant.
func (f *fixture) approve(t *testing.T, tenant string, version uint64, eps ...pluginingress.Endpoint) {
	t.Helper()
	ports := []workloadnetwork.Port{}
	for _, ep := range eps {
		p := "TCP"
		if ep.Protocol == pluginingress.UDP {
			p = "UDP"
		}
		ports = append(ports, workloadnetwork.Port{Protocol: p, Port: int(ep.Addr.Port())})
	}
	spec, err := json.Marshal(workloadnetwork.Spec{
		Selector: &workloadnetwork.Selector{MatchLabels: unit.Labels, Namespace: unit.Namespace},
		Ingress:  []workloadnetwork.Rule{{Peers: []workloadnetwork.Peer{{CIDR: "0.0.0.0/0"}}, Ports: ports}},
	})
	if err != nil {
		t.Fatalf("spec: %v", err)
	}
	sd, err := policy.Sign(context.Background(), f.keys, policy.Document{
		Kind: policy.KindWorkloadNetwork, Name: document, Tenant: tenant, Version: version, Spec: spec,
	})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := f.store.Put(context.Background(), tenant, sd); err != nil {
		t.Fatalf("Put: %v", err)
	}
}

// held returns a loopback TCP endpoint and the listener that holds its port.
// While it is held, free chooses another port.
func held(t *testing.T) (pluginingress.Endpoint, net.Listener) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return pluginingress.Endpoint{Addr: netip.MustParseAddrPort(l.Addr().String()), Protocol: pluginingress.TCP}, l
}

// free returns a loopback endpoint on a port nothing held a moment ago. Two
// calls for one protocol may return the same port: a test that needs two
// different ones holds the first (held) while it chooses the second.
func free(t *testing.T, p pluginingress.Protocol) pluginingress.Endpoint {
	t.Helper()
	var addr string
	if p == pluginingress.TCP {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr = l.Addr().String()
		_ = l.Close()
	} else {
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr = c.LocalAddr().String()
		_ = c.Close()
	}
	return pluginingress.Endpoint{Addr: netip.MustParseAddrPort(addr), Protocol: p}
}

func (f *fixture) wantOpen(t *testing.T, want ...pluginingress.Endpoint) {
	t.Helper()
	got := f.host.Endpoints()
	if len(got) != len(want) {
		t.Fatalf("open endpoints %v, want %v", got, want)
	}
	for _, ep := range want {
		if !slices.Contains(got, ep) {
			t.Fatalf("open endpoints %v, want %v", got, want)
		}
	}
}

// wantRefused checks the typed error and the audit record of one refusal.
func (f *fixture) wantRefused(t *testing.T, err error, ep pluginingress.Endpoint, cause error) {
	t.Helper()
	var refused *RefusedError
	if !errors.Is(err, ErrNotApproved) || !errors.As(err, &refused) {
		t.Fatalf("error %v, want a RefusedError that is ErrNotApproved", err)
	}
	if refused.Endpoint != ep || refused.Document != document || refused.Reason == "" {
		t.Fatalf("refusal %+v, want endpoint %s of document %s with a reason", refused.Refusal, ep, document)
	}
	if cause != nil && !errors.Is(err, cause) {
		t.Fatalf("error %v does not carry %v", err, cause)
	}
	if !slices.Contains(f.audit.refusals, refused.Refusal) {
		t.Fatalf("audit records %+v hold no record of %+v", f.audit.refusals, refused.Refusal)
	}
}

func TestApplyOpensTheApprovedPortsOnly(t *testing.T) {
	f := newFixture(t)
	unlisted, holder := held(t)
	tcp, udp := free(t, pluginingress.TCP), free(t, pluginingress.UDP)
	_ = holder.Close()
	f.approve(t, "system", 1, tcp, udp)

	if err := f.gate.Apply(context.Background(), []pluginingress.Endpoint{tcp, udp}); err != nil {
		t.Fatalf("Apply of the approved ports: %v", err)
	}
	f.wantOpen(t, tcp, udp)
	if len(f.audit.refusals) != 0 {
		t.Fatalf("audit records %+v for approved ports", f.audit.refusals)
	}

	err := f.gate.Apply(context.Background(), []pluginingress.Endpoint{tcp, unlisted, udp})
	f.wantRefused(t, err, unlisted, nil)
	f.wantOpen(t, tcp, udp)
	if len(f.audit.refusals) != 1 {
		t.Fatalf("audit records %+v, want one", f.audit.refusals)
	}

	if err := f.gate.Apply(context.Background(), nil); err != nil {
		t.Fatalf("Apply(nil): %v", err)
	}
	f.wantOpen(t)
}

func TestApplyDecidesTheProtocolAndTheFamily(t *testing.T) {
	f := newFixture(t)
	tcp := free(t, pluginingress.TCP)
	f.approve(t, "system", 1, tcp)
	udp := pluginingress.Endpoint{Addr: tcp.Addr, Protocol: pluginingress.UDP}
	f.wantRefused(t, f.gate.Apply(context.Background(), []pluginingress.Endpoint{udp}), udp, nil)
	v6 := pluginingress.Endpoint{Addr: netip.AddrPortFrom(netip.IPv6Loopback(), tcp.Addr.Port()), Protocol: pluginingress.TCP}
	f.wantRefused(t, f.gate.Apply(context.Background(), []pluginingress.Endpoint{v6}), v6, nil)
	f.wantOpen(t)

	mapped := tcp
	mapped.Addr = netip.AddrPortFrom(netip.AddrFrom16(tcp.Addr.Addr().As16()), tcp.Addr.Port())
	for range 2 { // the second call keeps what the first opened
		if err := f.gate.Apply(context.Background(), []pluginingress.Endpoint{mapped}); err != nil {
			t.Fatalf("Apply of the IPv4-mapped address: %v", err)
		}
		f.wantOpen(t, tcp)
	}
}

func TestDocumentThatDoesNotVerifyOpensNothing(t *testing.T) {
	f := newFixture(t)
	tcp := free(t, pluginingress.TCP)
	f.approve(t, "system", 1, tcp)
	if err := f.gate.Apply(context.Background(), []pluginingress.Endpoint{tcp}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	f.wantOpen(t, tcp)

	f.keys.retired = true
	f.wantRefused(t, f.gate.Apply(context.Background(), []pluginingress.Endpoint{tcp}), tcp, policy.ErrBadSignature)
	f.wantOpen(t)
}

func TestOnlyTheSystemTenantApproves(t *testing.T) {
	f := newFixture(t)
	tcp := free(t, pluginingress.TCP)
	f.approve(t, "acme", 1, tcp)
	f.wantRefused(t, f.gate.Apply(context.Background(), []pluginingress.Endpoint{tcp}), tcp, policy.ErrNotFound)
	f.wantOpen(t)
}

// The list selects units of its own tenant only, and the gate does not supply
// a tenant the caller left out.
func TestUnitOfAnotherTenantIsRefused(t *testing.T) {
	f := newFixture(t)
	tcp := free(t, pluginingress.TCP)
	f.approve(t, "system", 1, tcp)
	for _, tenant := range []string{"acme", ""} {
		other := unit
		other.Tenant = tenant
		gate, err := New(Config{Host: f.host, Docs: f.store, Auditor: f.audit, Document: document, Unit: other})
		if err != nil {
			t.Fatalf("New for a unit of tenant %q: %v", tenant, err)
		}
		f.wantRefused(t, gate.Apply(context.Background(), []pluginingress.Endpoint{tcp}), tcp, nil)
		f.wantOpen(t)
	}
}

// A port the list no longer holds closes even when another approved port
// cannot be opened.
func TestNarrowedListClosesThePortWhenAnotherCannotOpen(t *testing.T) {
	f := newFixture(t)
	busy, _ := held(t) // taken for the whole test
	first := free(t, pluginingress.TCP)

	f.approve(t, "system", 1, first)
	if err := f.gate.Apply(context.Background(), []pluginingress.Endpoint{first}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	f.approve(t, "system", 2, busy)
	err := f.gate.Apply(context.Background(), []pluginingress.Endpoint{first, busy})
	f.wantRefused(t, err, first, nil)
	if !errors.Is(err, pluginingress.ErrListen) {
		t.Fatalf("error %v does not carry ErrListen for the taken port", err)
	}
	f.wantOpen(t)
}

func TestRefusalStandsWhenTheAuditFails(t *testing.T) {
	f := newFixture(t)
	f.audit.err = errors.New("audit store is down")
	tcp := free(t, pluginingress.TCP)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := f.gate.Apply(ctx, []pluginingress.Endpoint{tcp})
	f.wantRefused(t, err, tcp, f.audit.err)
	if f.audit.ctxErr != nil {
		t.Fatalf("the audit record was written on a finished context: %v", f.audit.ctxErr)
	}
	f.wantOpen(t)
}

func TestApplyOnAClosedHost(t *testing.T) {
	f := newFixture(t)
	if err := f.host.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := f.gate.Apply(context.Background(), nil); !errors.Is(err, pluginingress.ErrClosed) {
		t.Fatalf("Apply on a closed host: %v, want ErrClosed", err)
	}
}

func TestNewRefusesAnIncompleteConfig(t *testing.T) {
	f := newFixture(t)
	full := Config{Host: f.host, Docs: f.store, Auditor: f.audit, Document: document}
	for i, strip := range []func(*Config){
		func(c *Config) { c.Host = nil },
		func(c *Config) { c.Docs = nil },
		func(c *Config) { c.Auditor = nil },
		func(c *Config) { c.Document = "" },
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			cfg := full
			strip(&cfg)
			if g, err := New(cfg); g != nil || !errors.Is(err, ErrInvalidGate) {
				t.Fatalf("New = %v, %v, want ErrInvalidGate", g, err)
			}
		})
	}
}
