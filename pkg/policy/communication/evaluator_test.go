package communication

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
	key := hmacKey("communication-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindCommunication, Name: "communication", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

func TestCommunicationKindDecisions(t *testing.T) {
	const (
		hub    = `{"topology":"hub_and_spoke"}`
		hybrid = `{"topology":"hybrid"}`
		p2p    = `{"topology":"peer_to_peer"}`
	)
	cases := []struct {
		name   string
		spec   string
		req    Request
		allow  bool
		reason string
	}{
		{"hub_and_spoke denies worker to worker", hub,
			Request{"worker", "worker", "advisory"}, false, orchestration.ErrWorkerToWorkerNotAllowed.Error()},
		{"hybrid allows an advisory action", hybrid,
			Request{"worker", "worker", "finding"}, true, "topology hybrid"},
		{"hybrid denies a non-advisory action", hybrid,
			Request{"worker", "worker", "assign_task"}, false, orchestration.ErrNonAdvisoryPeerMessage.Error()},
		{"peer_to_peer allows worker to worker", p2p,
			Request{"worker", "worker", "assign_task"}, true, "topology peer_to_peer"},
		{"hub_and_spoke allows lead to worker", hub,
			Request{"lead", "worker", "assign_task"}, true, "topology hub_and_spoke"},
		{"hybrid allows lead to worker", hybrid,
			Request{"lead", "worker", "assign_task"}, true, "topology hybrid"},
		{"peer_to_peer allows lead to worker", p2p,
			Request{"lead", "worker", "assign_task"}, true, "topology peer_to_peer"},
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
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindCommunication {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
		})
	}
}

func TestCommunicationKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{`{}`, `{"topology":""}`, `{"topology":"mesh"}`, `{"topology":"HYBRID"}`, `[]`} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
}

func TestCommunicationKindRefusesWrongInput(t *testing.T) {
	e, l, err := load(t, `{"topology":"hybrid"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, "worker"); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
