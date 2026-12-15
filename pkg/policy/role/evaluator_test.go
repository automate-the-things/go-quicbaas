package role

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
	key := hmacKey("role-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindRole, Name: "role", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

// queued is a RoleDemandReader with a fixed queue per role.
type queued map[orchestration.AgentRole]int

func (q queued) QueuedForRole(_ context.Context, _ string, role orchestration.AgentRole) (int, error) {
	return q[role], nil
}

func TestRoleKindDecisions(t *testing.T) {
	cases := []struct {
		name   string
		spec   string
		req    Request
		allow  bool
		reason string
	}{
		{"preferred role allowed", `{"prefer":"review","exclusive":true}`,
			Request{TenantID: "acme", Role: orchestration.AgentRoleReview, Capacity: 2, Live: 1}, true, ""},
		{"exclusive denies another role", `{"prefer":"review","exclusive":true}`,
			Request{TenantID: "acme", Role: orchestration.AgentRoleTriage, Capacity: 2}, false, "held exclusively for review"},
		{"reserved slot denies another role at capacity", `{"prefer":"review","reserve":1}`,
			Request{TenantID: "acme", Role: orchestration.AgentRoleTriage, Capacity: 2, Live: 1}, false, "1 slot(s) reserved for review"},
		{"reserved slot leaves free capacity", `{"prefer":"review","reserve":1}`,
			Request{TenantID: "acme", Role: orchestration.AgentRoleTriage, Capacity: 3, Live: 1}, true, ""},
		{"yields to the preferred role's queue", `{"prefer":"review"}`,
			Request{Demand: queued{orchestration.AgentRoleReview: 2}, TenantID: "acme", Role: orchestration.AgentRoleTriage, Capacity: 2},
			false, "yielding to 2 queued review job(s)"},
		{"no preference allows", `{}`,
			Request{TenantID: "acme", Role: orchestration.AgentRoleTriage, Capacity: 1, Live: 1}, true, ""},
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
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindRole {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
		})
	}
}

func TestRoleKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{
		`{"prefer":"review","reserve":-1}`,
		`{"prefer":"janitor"}`,
		`{"reserve":1}`,
		`{"prefer":"review","bogus":true}`,
		`[]`,
	} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
}

func TestRoleKindRefusesWrongInput(t *testing.T) {
	e, l, err := load(t, `{"prefer":"review"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, "review"); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
