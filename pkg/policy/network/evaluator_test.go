package network

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// hmacKey stands in for go-xkms: one key for every tenant.
type hmacKey []byte

func (k hmacKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, k)
	m.Write(payload)
	return "test", m.Sum(nil), nil
}

func (k hmacKey) Verify(ctx context.Context, tenant, _ string, payload, sig []byte) error {
	_, want, _ := k.Sign(ctx, tenant, payload)
	if !hmac.Equal(want, sig) {
		return errors.New("mismatch")
	}
	return nil
}

func load(t *testing.T, spec string) (*policy.Engine, *policy.Loaded, error) {
	t.Helper()
	ctx := context.Background()
	key := hmacKey("network-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindNetwork, Name: "network", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

func TestNetworkKindDecisions(t *testing.T) {
	bridge := `{"networks":["bridge"]}`
	cases := []struct {
		name   string
		spec   string
		req    Request
		allow  bool
		reason string
	}{
		{"bridge listed and effective bridge allowed", bridge,
			Request{Effective: orchestration.SandboxNetworkBridge}, true, "sandbox network bridge"},
		{"requested host denied", bridge,
			Request{Effective: orchestration.SandboxNetworkBridge, Requested: "host"}, false, "host"},
		{"requested host any case, padded, denied", bridge,
			Request{Effective: orchestration.SandboxNetworkBridge, Requested: "  HoSt "}, false, "host"},
		{"effective none not listed denied", bridge,
			Request{Effective: orchestration.SandboxNetworkNone}, false, "none"},
		{"effective none listed allowed", `{"networks":["bridge","none"]}`,
			Request{Effective: orchestration.SandboxNetworkNone}, true, "sandbox network none"},
		{"empty effective resolves to bridge", bridge,
			Request{}, true, "sandbox network bridge"},
		{"empty effective resolves to bridge, not listed", `{"networks":["none"]}`,
			Request{}, false, "bridge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, l, err := load(t, tc.spec)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			d, err := e.Evaluate(context.Background(), l, tc.req)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindNetwork {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
		})
	}
}

func TestNetworkKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{`{}`, `{"networks":null}`, `{"networks":[]}`,
		`{"networks":["host"]}`, `{"networks":["bridge"," HOST "]}`, `{"networks":["not a/name"]}`,
		`{"networks":[""]}`, `[]`} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
}

func TestNetworkKindRefusesWrongInput(t *testing.T) {
	e, l, err := load(t, `{"networks":["bridge"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, "bridge"); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
