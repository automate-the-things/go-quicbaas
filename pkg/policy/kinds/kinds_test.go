package kinds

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
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/pluginadmission"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/trust"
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

var key = hmacKey("kinds-policy-test-key")

func sign(t *testing.T, kind policy.Kind, spec string) policy.SignedDocument {
	t.Helper()
	sd, err := policy.Sign(context.Background(), key, policy.Document{
		Kind: kind, Name: string(kind) + "-doc", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	return sd
}

func TestNewRegistersEveryKind(t *testing.T) {
	e, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []policy.Kind{
		policy.KindIntake, policy.KindSandbox, policy.KindMount, policy.KindNetwork, policy.KindTrust,
		policy.KindCommunication, policy.KindRole, policy.KindLifecycle, policy.KindSpend,
		policy.KindAdmission, policy.KindWorkloadNetwork, policy.KindPluginAdmission,
	} {
		if !e.Has(k) {
			t.Errorf("engine has no evaluator for %q", k)
		}
	}
	if n := len(Evaluators()); n != 12 {
		t.Errorf("len(Evaluators()) = %d, want 12", n)
	}
}

// TestEngine_HoldsPluginAdmission: the engine loads a signed plugin admission
// document and decides by it, refuses one that does not validate, and, since
// this build has no release key, admits no package under an empty one.
func TestEngine_HoldsPluginAdmission(t *testing.T) {
	ctx := context.Background()
	e, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Has(policy.KindPluginAdmission) {
		t.Fatal("the engine has no evaluator for plugin-admission")
	}
	l, err := e.Load(ctx, "acme", sign(t, policy.KindPluginAdmission, `{}`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	d, err := e.Evaluate(ctx, l, pluginadmission.Facts{
		Plugin: "hello", Key: []byte("a key of no release"), LogProof: true, ProvenanceLevel: 3, SBOM: true,
		Isolation: pluginadmission.IsolationConfidentialVM, Scope: pluginadmission.ScopeTenant, Tenancy: pluginadmission.TenancyTenant,
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if d.Allow || d.Kind != policy.KindPluginAdmission || !strings.Contains(d.Reason, "publisher") {
		t.Errorf("decision = %+v, want a refusal of the publisher", d)
	}
	if _, err := e.Load(ctx, "acme", sign(t, policy.KindPluginAdmission, `{"isolation":{"ours":"process"}}`)); !errors.Is(err, policy.ErrInvalidSpec) {
		t.Errorf("Load of a wrong isolation class: err = %v, want ErrInvalidSpec", err)
	}
}

func TestNewRefusesIAM(t *testing.T) {
	e, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []policy.Kind{"iam", "authorization"} {
		if _, err := e.Load(context.Background(), "acme", sign(t, k, `{}`)); !errors.Is(err, policy.ErrIAMKind) {
			t.Errorf("Load %q: err = %v, want ErrIAMKind", k, err)
		}
	}
}

func TestNewLoadsAndDispatches(t *testing.T) {
	ctx := context.Background()
	e, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	tl, err := e.Load(ctx, "acme", sign(t, policy.KindTrust, `{"policy":"pinned"}`))
	if err != nil {
		t.Fatalf("Load trust: %v", err)
	}
	sl, err := e.Load(ctx, "acme", sign(t, policy.KindSandbox, `{"policy":"required"}`))
	if err != nil {
		t.Fatalf("Load sandbox: %v", err)
	}

	d, err := e.Evaluate(ctx, tl, trust.Request{
		Requested:    orchestration.TrustLevelDefault,
		ServerPolicy: orchestration.TrustPolicyOptIn,
		Caps:         orchestration.TrustCapabilities{DigestPinning: true},
	})
	if err != nil {
		t.Fatalf("Evaluate trust: %v", err)
	}
	if !d.Allow || d.Kind != policy.KindTrust || !strings.Contains(d.Reason, "trust level pinned") {
		t.Errorf("trust decision = %+v", d)
	}

	d, err = e.Evaluate(ctx, sl, sandbox.Request{
		Requested:           orchestration.SandboxModeNone,
		DaemonPolicy:        orchestration.SandboxPolicyOptIn,
		HasContainerRuntime: true,
	})
	if err != nil {
		t.Fatalf("Evaluate sandbox: %v", err)
	}
	if d.Allow || d.Kind != policy.KindSandbox {
		t.Errorf("sandbox decision = %+v, want a deny", d)
	}

	// A trust document is decided by the trust evaluator, never the sandbox one.
	if _, err := e.Evaluate(ctx, tl, sandbox.Request{}); err == nil {
		t.Error("trust document evaluated a sandbox.Request")
	}
}

func TestNewNeedsVerifier(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Load(context.Background(), "acme", sign(t, policy.KindTrust, `{"policy":"pinned"}`)); !errors.Is(err, policy.ErrNoVerifier) {
		t.Errorf("Load err = %v, want ErrNoVerifier", err)
	}
}
