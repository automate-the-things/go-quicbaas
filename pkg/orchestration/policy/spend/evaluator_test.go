package spend

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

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
	key := hmacKey("spend-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindSpend, Name: "spend", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

// fiveHours is a five-hour window of 1000 tokens (Size is nanoseconds).
var fiveHours = `{"windows":[{"name":"five-hour","size":18000000000000,"max_tokens":1000}]}`

func used(tokens int64) func(from, to time.Time) (*orchestration.ConsumptionRollup, error) {
	return func(_, _ time.Time) (*orchestration.ConsumptionRollup, error) {
		r := &orchestration.ConsumptionRollup{}
		r.TotalTokens = tokens
		return r, nil
	}
}

func TestSpendKindDecisions(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		req    Request
		allow  bool
		reason string
	}{
		{"under the window limit allowed", Request{EstimatedTokens: 100, Now: now, Read: used(500)}, true, "within"},
		{"at the window limit allowed", Request{EstimatedTokens: 500, Now: now, Read: used(500)}, true, "within"},
		{"over the token limit denied naming the window", Request{EstimatedTokens: 600, Now: now, Read: used(500)}, false, "(five-hour) used 500 of 1000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, l, err := load(t, fiveHours)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			d, err := e.Evaluate(context.Background(), l, tc.req)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindSpend {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
		})
	}
}

func TestSpendKindReadErrorIsNoDecision(t *testing.T) {
	e, l, err := load(t, fiveHours)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("ledger unavailable")
	failing := func(_, _ time.Time) (*orchestration.ConsumptionRollup, error) { return nil, boom }
	for name, req := range map[string]Request{
		"read error": {EstimatedTokens: 1, Now: time.Now(), Read: failing},
		"nil read":   {EstimatedTokens: 1, Now: time.Now()},
	} {
		d, err := e.Evaluate(context.Background(), l, req)
		if err == nil {
			t.Errorf("%s: Evaluate = %+v, want an error", name, d)
		}
		if d.Allow {
			t.Errorf("%s: a failed read allowed", name)
		}
	}
}

func TestSpendKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{
		`{"windows":[{"name":"five-hour","size":0,"max_tokens":1000}]}`,
		`{"windows":[{"name":"","size":1000,"max_tokens":1000}]}`,
		`{"windows":[{"name":"five-hour","size":1000}]}`,
		`{"windows":[{"name":"five-hour","size":1000,"max_tokens":-1}]}`,
		`{"windows":[{"name":"w","size":1000,"max_tokens":1},{"name":"w","size":1000,"max_tokens":1}]}`,
		`{"windows":[],"bogus":true}`,
		`[]`,
	} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
}

func TestSpendKindRefusesWrongInput(t *testing.T) {
	e, l, err := load(t, fiveHours)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, int64(1)); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
