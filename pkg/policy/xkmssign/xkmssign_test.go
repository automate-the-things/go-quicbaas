package xkmssign

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
)

// fakeOps is an in-memory KeyOps: one P-256 key per key ID.
type fakeOps struct {
	keys      map[string]*ecdsa.PrivateKey
	verifyErr error
}

func newFakeOps(t *testing.T, keyIDs ...string) *fakeOps {
	t.Helper()
	f := &fakeOps{keys: map[string]*ecdsa.PrivateKey{}}
	for _, id := range keyIDs {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		f.keys[id] = k
	}
	return f
}

func (f *fakeOps) Sign(_ context.Context, keyID string, input []byte, hashAlgorithm string, preHashed bool) ([]byte, error) {
	if hashAlgorithm != HashAlgorithm || preHashed {
		return nil, errors.New("fake: unexpected hash mode")
	}
	k, ok := f.keys[keyID]
	if !ok {
		return nil, errors.New("fake: no key " + keyID)
	}
	d := sha256.Sum256(input)
	return ecdsa.SignASN1(rand.Reader, k, d[:])
}

func (f *fakeOps) Verify(_ context.Context, keyID string, input, signature []byte, hashAlgorithm string) (bool, error) {
	if f.verifyErr != nil {
		return false, f.verifyErr
	}
	if hashAlgorithm != HashAlgorithm {
		return false, errors.New("fake: unexpected hash")
	}
	k, ok := f.keys[keyID]
	if !ok {
		return false, errors.New("fake: no key " + keyID)
	}
	d := sha256.Sum256(input)
	return ecdsa.VerifyASN1(&k.PublicKey, d[:], signature), nil
}

func sandboxDoc(tenant string) policy.Document {
	return policy.Document{
		Kind: policy.KindSandbox, Name: "sandbox", Tenant: tenant, Version: 1,
		Spec: json.RawMessage(`{"policy":"opt-in"}`),
	}
}

func newAdapter(t *testing.T, ops KeyOps) *Adapter {
	t.Helper()
	a, err := New(ops, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func newEngine(t *testing.T, v policy.Verifier) *policy.Engine {
	t.Helper()
	eng, err := policy.NewEngine(v, sandbox.Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

// The policy-signing key lives in the tenant's own KMS namespace, as the KMS
// service scopes a non-system tenant's keys; the system tenant's is bare.
func TestDefaultKeyForIsTenantScoped(t *testing.T) {
	if got := DefaultKeyFor("acme"); got != "tenant/acme/policy-signing-acme" {
		t.Errorf("DefaultKeyFor(acme) = %q, want tenant/acme/policy-signing-acme", got)
	}
	sys := qrdbsdk.SystemTenantID
	if got := DefaultKeyFor(sys); got != KeyName(sys) {
		t.Errorf("DefaultKeyFor(system) = %q, want the bare %q", got, KeyName(sys))
	}
}

func TestIsSigningKey(t *testing.T) {
	sys := qrdbsdk.SystemTenantID
	for id, want := range map[string]bool{
		DefaultKeyFor("acme"):                    true,
		VersionedKeyID(DefaultKeyFor("acme"), 2): true,
		DefaultKeyFor(sys):                       true,
		VersionedKeyID(DefaultKeyFor(sys), 3):    true,
		"tenant/acme/policy-signing-other":       false,
		"tenant/acme/release-signing":            false,
		"tenant/acme":                            false,
		KeyName("acme"):                          true,
		VersionedKeyID(KeyName("acme"), 2):       true,
		DefaultKeyFor("acme") + "_v2":            true,
		DefaultKeyFor(sys) + "_v12":              true,
		DefaultKeyFor("acme_v2"):                 true,
		DefaultKeyFor("acme_v2") + "_v3":         true,
		DefaultKeyFor("acme") + "_v1":            false,
		DefaultKeyFor("acme") + "_v02x":          false,
		DefaultKeyFor("acme") + "_v":             false,
		"tenant/acme/policy-signing-other_v2":    false,
		"tenant/acme/release-signing_v2":         false,
		"policy-signing-":                        false,
		"release-signing":                        false,
		"":                                       false,
	} {
		if got := IsSigningKey(id); got != want {
			t.Errorf("IsSigningKey(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	a := newAdapter(t, newFakeOps(t, DefaultKeyFor("acme")))
	sd, err := policy.Sign(ctx, a, sandboxDoc("acme"))
	if err != nil {
		t.Fatal(err)
	}
	if sd.KeyID != "tenant/acme/policy-signing-acme" {
		t.Fatalf("keyID = %q", sd.KeyID)
	}
	eng := newEngine(t, a)
	l, err := eng.Load(ctx, "acme", sd)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if l.Document().Tenant != "acme" {
		t.Fatalf("loaded tenant %q", l.Document().Tenant)
	}
}

// A document signed before the key moved under the tenant's KMS scope names
// the bare key ID; it still verifies, a new signature uses the scoped ID, and
// another tenant's bare key ID is still refused.
func TestXKMSSign_VerifiesDocumentSignedWithPreviousKeyID(t *testing.T) {
	ctx := context.Background()
	ops := newFakeOps(t, KeyName("acme"), DefaultKeyFor("acme"), KeyName("other"))
	before, err := New(ops, KeyName)
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, before, sandboxDoc("acme"))
	if err != nil {
		t.Fatal(err)
	}
	if sd.KeyID != KeyName("acme") {
		t.Fatalf("pre-change keyID = %q, want %q", sd.KeyID, KeyName("acme"))
	}
	a := newAdapter(t, ops)
	if _, err := newEngine(t, a).Load(ctx, "acme", sd); err != nil {
		t.Fatalf("load of a document signed with the previous key ID: %v", err)
	}
	resigned, err := policy.Sign(ctx, a, sandboxDoc("acme"))
	if err != nil {
		t.Fatal(err)
	}
	if resigned.KeyID != DefaultKeyFor("acme") {
		t.Fatalf("new keyID = %q, want %q", resigned.KeyID, DefaultKeyFor("acme"))
	}
	if err := a.Verify(ctx, "acme", KeyName("other"), []byte("p"), []byte("s")); !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("another tenant's previous key ID: err = %v, want ErrWrongTenant", err)
	}
	custom, err := New(ops, DefaultKeyFor)
	if err != nil {
		t.Fatal(err)
	}
	if err := custom.Verify(ctx, "acme", KeyName("acme"), []byte("p"), []byte("s")); !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("an explicit key mapping accepted the previous key ID: err = %v", err)
	}
}

// A resolver key ID that itself contains the generation separator verifies
// its own generation-1 envelope; the envelope ID is read relative to the
// known key ID, not parsed on its own (#3776).
func TestXKMSSign_CustomKeyIDWithGenerationSeparator(t *testing.T) {
	ctx := context.Background()
	ops := newFakeOps(t, "policy#v2", "policy")
	a, err := New(ops, func(string) string { return "policy#v2" })
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, a, sandboxDoc("acme"))
	if err != nil {
		t.Fatal(err)
	}
	if sd.KeyID != "policy#v2" {
		t.Fatalf("keyID = %q, want policy#v2", sd.KeyID)
	}
	if _, err := newEngine(t, a).Load(ctx, "acme", sd); err != nil {
		t.Fatalf("load of a generation-1 envelope under a key ID containing #v: %v", err)
	}
	if err := a.Verify(ctx, "acme", "policy", []byte("p"), []byte("s")); !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("the key ID's prefix accepted: err = %v, want ErrWrongTenant", err)
	}
	if err := a.Verify(ctx, "acme", "policy#v2#v02", []byte("p"), []byte("s")); !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("a non-canonical generation accepted: err = %v, want ErrWrongTenant", err)
	}
}

func TestTamperedPayloadRefused(t *testing.T) {
	ctx := context.Background()
	a := newAdapter(t, newFakeOps(t, DefaultKeyFor("acme")))
	sd, err := policy.Sign(ctx, a, sandboxDoc("acme"))
	if err != nil {
		t.Fatal(err)
	}
	sd.Document.Spec = json.RawMessage(`{"policy":"disabled"}`)
	_, err = newEngine(t, a).Load(ctx, "acme", sd)
	if !errors.Is(err, policy.ErrBadSignature) {
		t.Fatalf("err = %v, want ErrBadSignature", err)
	}
	// Directly, too.
	payload, _ := sd.Document.Payload()
	if err := a.Verify(ctx, "acme", sd.KeyID, payload, sd.Signature); !errors.Is(err, policy.ErrBadSignature) {
		t.Fatalf("verify err = %v, want ErrBadSignature", err)
	}
}

func TestOtherTenantsKeyRefused(t *testing.T) {
	ctx := context.Background()
	a := newAdapter(t, newFakeOps(t, DefaultKeyFor("acme"), DefaultKeyFor("beta")))
	sdB, err := policy.Sign(ctx, a, sandboxDoc("beta"))
	if err != nil {
		t.Fatal(err)
	}
	// Tenant A's document carrying tenant B's key and signature.
	doc := sandboxDoc("acme")
	payload, _ := doc.Payload()
	keyID, sigB, err := a.Sign(ctx, "beta", payload)
	if err != nil {
		t.Fatal(err)
	}
	if keyID != sdB.KeyID {
		t.Fatalf("keyID %q != %q", keyID, sdB.KeyID)
	}
	if err := a.Verify(ctx, "acme", keyID, payload, sigB); !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("verify err = %v, want ErrWrongTenant", err)
	}
	_, err = newEngine(t, a).Load(ctx, "acme",
		policy.SignedDocument{Document: doc, KeyID: keyID, Signature: sigB})
	if !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("load err = %v, want ErrWrongTenant", err)
	}
}

func TestKeyOpsErrorWrapped(t *testing.T) {
	ctx := context.Background()
	sentinel := errors.New("backend down")
	ops := newFakeOps(t, DefaultKeyFor("acme"))
	ops.verifyErr = sentinel
	a := newAdapter(t, ops)
	err := a.Verify(ctx, "acme", DefaultKeyFor("acme"), []byte("x"), []byte("y"))
	if !errors.Is(err, sentinel) || errors.Is(err, policy.ErrBadSignature) {
		t.Fatalf("err = %v, want the KeyOps error only", err)
	}
	// Sign with a key that does not exist surfaces the KeyOps error.
	if _, _, err := a.Sign(ctx, "nokey", []byte("x")); err == nil {
		t.Fatal("sign with a missing key succeeded")
	}
}

func TestNilAndEmptyArguments(t *testing.T) {
	ctx := context.Background()
	if _, err := New(nil, nil); !errors.Is(err, ErrNilKeyOps) {
		t.Fatalf("New(nil) err = %v", err)
	}
	custom, err := New(newFakeOps(t, "k-acme"), func(tn string) string { return "k-" + tn })
	if err != nil {
		t.Fatal(err)
	}
	if id, _, err := custom.Sign(ctx, "acme", []byte("x")); err != nil || id != "k-acme" {
		t.Fatalf("custom keyFor: id=%q err=%v", id, err)
	}
	a := newAdapter(t, newFakeOps(t, DefaultKeyFor("acme")))
	if _, _, err := a.Sign(ctx, "", []byte("x")); !errors.Is(err, policy.ErrTenantRequired) {
		t.Fatalf("Sign empty tenant err = %v", err)
	}
	if err := a.Verify(ctx, "", DefaultKeyFor("acme"), []byte("x"), []byte("y")); !errors.Is(err, policy.ErrTenantRequired) {
		t.Fatalf("Verify empty tenant err = %v", err)
	}
	if err := a.Verify(ctx, "acme", "", []byte("x"), []byte("y")); !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("Verify empty keyID err = %v", err)
	}
}

func TestVersionedKeyIDRoundTrip(t *testing.T) {
	base := DefaultKeyFor("acme")
	if got := VersionedKeyID(base, 1); got != base {
		t.Fatalf("generation 1 = %q, want the bare key ID", got)
	}
	for _, v := range []int{1, 2, 17} {
		gotBase, gotV, err := ParseVersionedKeyID(VersionedKeyID(base, v))
		if err != nil || gotBase != base || gotV != v {
			t.Fatalf("parse(%d) = %q, %d, %v", v, gotBase, gotV, err)
		}
	}
	for _, bad := range []string{base + "#v", base + "#v1", base + "#v02", base + "#vx", base + "#v-3"} {
		if _, _, err := ParseVersionedKeyID(bad); err == nil {
			t.Fatalf("%q parsed", bad)
		}
	}
}

// Without versioned key operations, an envelope naming a later generation is
// refused rather than checked against the base key.
func TestVersionedEnvelopeNeedsVersionedOps(t *testing.T) {
	ops := newFakeOps(t, DefaultKeyFor("acme"))
	a := newAdapter(t, ops)
	ctx := context.Background()
	keyID, sig, err := a.Sign(ctx, "acme", []byte("p"))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Verify(ctx, "acme", keyID, []byte("p"), sig); err != nil {
		t.Fatalf("generation 1 envelope: %v", err)
	}
	if err := a.Verify(ctx, "acme", VersionedKeyID(keyID, 2), []byte("p"), sig); !errors.Is(err, policy.ErrBadSignature) {
		t.Fatalf("generation 2 envelope: %v, want ErrBadSignature", err)
	}
	if err := a.Verify(ctx, "acme", keyID+"#vx", []byte("p"), sig); !errors.Is(err, policy.ErrWrongTenant) {
		t.Fatalf("malformed generation: %v, want ErrWrongTenant", err)
	}
}
