package trust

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
	key := hmacKey("trust-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindTrust, Name: "trust", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

var (
	allCaps = orchestration.TrustCapabilities{DigestPinning: true, HostTPM: true, MeasuredLaunch: true}
	noTPM   = orchestration.TrustCapabilities{DigestPinning: true}
)

func TestTrustKindDecisions(t *testing.T) {
	cases := []struct {
		name   string
		spec   string
		req    Request
		allow  bool
		reason string
	}{
		{"pinned tenant denies an explicit none under an opt-in server", `{"policy":"pinned"}`,
			Request{Requested: orchestration.TrustLevelNone, ServerPolicy: orchestration.TrustPolicyOptIn, Caps: allCaps},
			false, "requires at least trust level pinned"},
		{"opt-in tenant never loosens a measured server", `{"policy":"opt-in"}`,
			Request{Requested: orchestration.TrustLevelAttested, ServerPolicy: orchestration.TrustPolicyMeasured, Caps: allCaps},
			false, "requires at least trust level measured"},
		{"a level the host cannot prove is a deny", `{"policy":"attested"}`,
			Request{Requested: orchestration.TrustLevelDefault, ServerPolicy: orchestration.TrustPolicyOptIn, Caps: noTPM},
			false, "does not support"},
		{"default resolves to the server's tighter floor", `{"policy":"pinned"}`,
			Request{Requested: orchestration.TrustLevelDefault, ServerPolicy: orchestration.TrustPolicyAttested, Caps: allCaps},
			true, "trust level attested"},
		{"default resolves to the tenant's tighter floor", `{"policy":"measured"}`,
			Request{Requested: orchestration.TrustLevelDefault, ServerPolicy: orchestration.TrustPolicyOptIn, Caps: allCaps},
			true, "trust level measured"},
		{"opt-in allows none without host capabilities", `{"policy":"opt-in"}`,
			Request{Requested: orchestration.TrustLevelNone, ServerPolicy: orchestration.TrustPolicyOptIn},
			true, "trust level none"},
		{"an explicit higher level is kept", `{"policy":"pinned"}`,
			Request{Requested: orchestration.TrustLevelMeasured, ServerPolicy: orchestration.TrustPolicyOptIn, Caps: allCaps},
			true, "trust level measured"},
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
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindTrust {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
		})
	}
}

func TestTrustKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{
		`{"policy":"paranoid"}`,
		`{"policy":"pinned","bogus":true}`,
		`{}`,
		`[]`,
	} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
	// Sign refuses a spec that is not JSON, so hand Load one directly.
	e, err := policy.NewEngine(hmacKey("trust-policy-test-key"), Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Load(context.Background(), "acme", policy.SignedDocument{
		Document: policy.Document{Kind: policy.KindTrust, Name: "trust", Tenant: "acme", Version: 1, Spec: json.RawMessage(`not json`)},
		KeyID:    "test", Signature: []byte("sig"),
	})
	if !errors.Is(err, policy.ErrInvalidSpec) {
		t.Errorf("not JSON: Load err = %v, want ErrInvalidSpec", err)
	}
}

func TestTrustKindWrongInput(t *testing.T) {
	e, l, err := load(t, `{"policy":"pinned"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, "pinned"); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
