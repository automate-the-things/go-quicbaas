package kinds

import (
	"context"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	qbcrypto "github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/pluginadmission"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/trust"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/processunit"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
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
		policy.KindAdmission, policy.KindWorkloadNetwork, policy.KindProcessUnit, policy.KindPluginAdmission,
	} {
		if !e.Has(k) {
			t.Errorf("engine has no evaluator for %q", k)
		}
	}
	if n := len(Evaluators()); n != 13 {
		t.Errorf("len(Evaluators()) = %d, want 13", n)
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

// xkmsSigner signs and verifies policies through go-xkms's software backend,
// with a signing key of its own for each tenant.
func xkmsSigner(t *testing.T, tenants ...string) *xkmssign.Adapter {
	t.Helper()
	dbxkms.Reset()
	t.Cleanup(dbxkms.Reset)

	keyStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	certStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	software, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{KeyStorage: keyStorage})
	require.NoError(t, err)
	service, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{Backend: software, CertStorage: certStorage})
	require.NoError(t, err)
	log, err := logger.New(logger.Default())
	require.NoError(t, err)
	require.NoError(t, dbxkms.Initialize(&dbxkms.Config{
		DefaultBackend: "software",
		Backends:       map[string]xkmssdk.ServiceBackend{"software": service},
		Logger:         logger.NewAdapter(log),
	}))
	backend, err := kms.NewXKMSBackend(&kms.XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: logger.NewAdapter(log)})
	require.NoError(t, err)
	registry := kms.NewBackendRegistry(nil)
	require.NoError(t, registry.Register("software", backend, 100))
	manager, err := kms.NewKMSService(&kms.KMSServiceOptions{Registry: registry})
	require.NoError(t, err)

	for _, tn := range tenants {
		_, err := manager.GenerateKey(tenantctx.WithSystem(context.Background()), &xkmssdk.KeyAttributes{
			CN:            xkmssign.DefaultKeyFor(tn),
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		})
		require.NoError(t, err, "generate the key of %s", tn)
	}
	a, err := xkmssign.New(qbcrypto.NewMemoryCryptoManager(manager), nil)
	require.NoError(t, err)
	return a
}

// countingEvaluator is the process-unit evaluator with a count of the
// documents that reach it.
type countingEvaluator struct {
	processunit.Evaluator
	calls int
}

func (c *countingEvaluator) ValidateFor(tenant string, spec json.RawMessage) error {
	c.calls++
	return c.Evaluator.ValidateFor(tenant, spec)
}

func (c *countingEvaluator) EvaluateFor(ctx context.Context, tenant string, spec json.RawMessage, input any) (policy.Decision, error) {
	c.calls++
	return c.Evaluator.EvaluateFor(ctx, tenant, spec, input)
}

// memResolver gives each tenant its own in-memory go-qrdb store.
type memResolver map[string]qrdbsdk.KVStore

func (r memResolver) Resolve(_ context.Context, tenant string) (qrdbsdk.KVStore, error) {
	if _, ok := r[tenant]; !ok {
		r[tenant] = qrdbsdk.NewMemoryKVStore()
	}
	return r[tenant], nil
}

const processUnitSpec = `{
	"capabilities": ["NET_BIND_SERVICE"],
	"seccomp_profile": {
		"defaultAction": "SCMP_ACT_ERRNO",
		"syscalls": [{"names": ["read", "write", "exit_group"], "action": "SCMP_ACT_ALLOW"}]
	},
	"run_as_user": 1000,
	"run_as_group": 1000,
	"limits": {"cpu_millis": 500, "memory_bytes": 67108864, "pids": 64},
	"paths": [{"path": "/var/lib/unit", "writable": true}, {"path": "/etc/unit"}],
	"holds_processes": true
}`

// TestEngine_HoldsProcessUnit: the engine stores, serves and decides a
// process-unit document of the system tenant, refuses one of another tenant,
// and gives the evaluator no document whose signature does not verify.
func TestEngine_HoldsProcessUnit(t *testing.T) {
	const system = tenantctx.SystemTenantID
	ctx := tenantctx.WithSystem(context.Background())
	signer := xkmsSigner(t, system, "acme")
	document := func(tenant string) policy.SignedDocument {
		sd, err := policy.Sign(ctx, signer, policy.Document{
			Kind: policy.KindProcessUnit, Name: "agent", Tenant: tenant, Version: 1, Spec: json.RawMessage(processUnitSpec),
		})
		require.NoError(t, err)
		return sd
	}
	template := func(caps ...string) *processunit.Template {
		return &processunit.Template{
			Class:          processunit.ClassProcess,
			IsolationClass: processunit.IsolationNode,
			Binary:         processunit.Binary{Path: "/usr/libexec/unit/agent", Digest: "sha256:" + strings.Repeat("a", 64)},
			Command:        []string{"/usr/libexec/unit/agent"},
			Security:       processunit.SecurityRequest{Capabilities: caps},
		}
	}

	e, err := New(signer)
	require.NoError(t, err)
	store, err := policy.NewStore(memResolver{}, e)
	require.NoError(t, err)

	t.Run("a document of the system tenant", func(t *testing.T) {
		require.NoError(t, store.Put(ctx, system, document(system)))
		d, err := store.Evaluate(ctx, system, policy.KindProcessUnit, "agent", template("NET_BIND_SERVICE"))
		require.NoError(t, err)
		require.True(t, d.Allow, d.Reason)
		require.Equal(t, policy.KindProcessUnit, d.Kind)

		d, err = store.Evaluate(ctx, system, policy.KindProcessUnit, "agent", template("SYS_ADMIN"))
		require.NoError(t, err)
		require.False(t, d.Allow)
	})

	t.Run("a document of another tenant", func(t *testing.T) {
		sd := document("acme")
		_, err := e.Load(ctx, "acme", sd)
		require.ErrorIs(t, err, policy.ErrInvalidSpec)
		require.ErrorIs(t, err, processunit.ErrNotSystemTenant)

		require.ErrorIs(t, store.Put(ctx, "acme", sd), processunit.ErrNotSystemTenant)
		_, err = store.Get(ctx, "acme", policy.KindProcessUnit, "agent")
		require.ErrorIs(t, err, policy.ErrNotFound)

		_, err = e.Load(ctx, system, sd)
		require.ErrorIs(t, err, policy.ErrWrongTenant)
	})

	t.Run("no way past verification", func(t *testing.T) {
		ev := &countingEvaluator{}
		e, err := policy.NewEngine(signer, ev)
		require.NoError(t, err)
		store, err := policy.NewStore(memResolver{}, e)
		require.NoError(t, err)

		for name, tc := range map[string]struct {
			change func(*policy.SignedDocument)
			want   error
		}{
			"changed spec": {func(sd *policy.SignedDocument) {
				sd.Document.Spec = json.RawMessage(strings.Replace(processUnitSpec, "NET_BIND_SERVICE", "SYS_ADMIN", 1))
			}, policy.ErrBadSignature},
			"changed version": {func(sd *policy.SignedDocument) { sd.Document.Version++ }, policy.ErrBadSignature},
			"changed signature": {func(sd *policy.SignedDocument) {
				sd.Signature = append([]byte(nil), sd.Signature...)
				sd.Signature[len(sd.Signature)-1] ^= 0xff
			}, policy.ErrBadSignature},
			"key of another tenant": {func(sd *policy.SignedDocument) {
				payload, err := sd.Document.Payload()
				require.NoError(t, err)
				sd.KeyID, sd.Signature, err = signer.Sign(ctx, "acme", payload)
				require.NoError(t, err)
			}, policy.ErrBadSignature},
			"no signature": {func(sd *policy.SignedDocument) { sd.Signature = nil }, policy.ErrUnsigned},
			"no key id":    {func(sd *policy.SignedDocument) { sd.KeyID = "" }, policy.ErrUnsigned},
		} {
			t.Run(name, func(t *testing.T) {
				sd := document(system)
				tc.change(&sd)
				l, err := e.Load(ctx, system, sd)
				require.ErrorIs(t, err, tc.want)
				require.Nil(t, l)
				require.ErrorIs(t, store.Put(ctx, system, sd), tc.want)

				_, err = e.Evaluate(ctx, l, template())
				require.ErrorIs(t, err, policy.ErrNotLoaded)
				_, err = e.Evaluate(ctx, &policy.Loaded{}, template())
				require.ErrorIs(t, err, policy.ErrNotLoaded)
				require.Zero(t, ev.calls, "the evaluator saw a document that did not verify")
			})
		}

		_, err = e.Load(ctx, system, document(system))
		require.NoError(t, err)
		require.Equal(t, 1, ev.calls, "a verified document reaches the evaluator")
	})
}
