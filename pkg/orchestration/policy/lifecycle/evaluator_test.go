package lifecycle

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
	key := hmacKey("lifecycle-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindLifecycle, Name: "lifecycle", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

func daemonOf(t *testing.T, commands ...string) orchestration.JobLifecyclePolicy {
	t.Helper()
	g, err := orchestration.NewExecutionGuard(commands)
	if err != nil {
		t.Fatal(err)
	}
	return orchestration.JobLifecyclePolicy{Guard: g}
}

func TestLifecycleKindDecisions(t *testing.T) {
	daemon := daemonOf(t, "make test", "make lint")
	spec := `{"commands":["make test","go vet ./..."]}`
	cases := []struct {
		name   string
		spec   string
		req    Request
		allow  bool
		reason string
	}{
		{"command both list is allowed", spec,
			Request{daemon, "tests", "make test"}, true, "criterion tests allowed"},
		{"command both list, padded, is allowed", spec,
			Request{daemon, "tests", "  make test "}, true, "criterion tests allowed"},
		{"daemon-only command denied", spec,
			Request{daemon, "lint", "make lint"}, false, "lint"},
		{"document-only command denied", spec,
			Request{daemon, "vet", "go vet ./..."}, false, "vet"},
		{"zero daemon guard denies everything", spec,
			Request{orchestration.JobLifecyclePolicy{}, "tests", "make test"}, false, "tests"},
		{"empty document list denies everything", `{"commands":[]}`,
			Request{daemon, "tests", "make test"}, false, "tests"},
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
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindLifecycle {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
			if !d.Allow && strings.Contains(d.Reason, strings.TrimSpace(tc.req.Command)) {
				t.Errorf("deny reason %q carries the command text", d.Reason)
			}
		})
	}
}

func TestLifecycleKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{`{}`, `{"commands":null}`, `{"commands":[""]}`, `{"commands":["make test","   "]}`,
		`{"commands":["make test"],"extra":true}`, `[]`} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
	if _, _, err := load(t, `{"commands":[]}`); err != nil {
		t.Errorf("empty commands: Load err = %v, want nil", err)
	}
}

func TestLifecycleKindRefusesWrongInput(t *testing.T) {
	e, l, err := load(t, `{"commands":["make test"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, "make test"); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
