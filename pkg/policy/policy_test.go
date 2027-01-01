package policy

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

// hmacKeys stands in for go-xkms in these unit tests: one key per tenant.
type hmacKeys map[string][]byte

func (k hmacKeys) Sign(_ context.Context, tenant string, payload []byte) (string, []byte, error) {
	key, ok := k[tenant]
	if !ok {
		return "", nil, fmt.Errorf("no key for %q", tenant)
	}
	m := hmac.New(sha256.New, key)
	m.Write(payload)
	return tenant + "/policy", m.Sum(nil), nil
}

func (k hmacKeys) Verify(ctx context.Context, tenant, keyID string, payload, sig []byte) error {
	if keyID != tenant+"/policy" {
		return fmt.Errorf("key %q is not %q's", keyID, tenant)
	}
	_, want, err := k.Sign(ctx, tenant, payload)
	if err != nil {
		return err
	}
	if !hmac.Equal(want, sig) {
		return errors.New("mismatch")
	}
	return nil
}

// limitEval is a test kind: allow while input <= spec.max.
type limitEval struct{ kind Kind }

type limitSpec struct {
	Max *int `json:"max"`
}

func (l limitEval) Kind() Kind { return l.kind }

func (limitEval) Validate(raw json.RawMessage) error {
	var s limitSpec
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	if s.Max == nil {
		return errors.New("max required")
	}
	return nil
}

func (limitEval) Evaluate(_ context.Context, raw json.RawMessage, input any) (Decision, error) {
	var s limitSpec
	if err := json.Unmarshal(raw, &s); err != nil {
		return Decision{}, err
	}
	n, ok := input.(int)
	if !ok {
		return Decision{}, fmt.Errorf("input %T, want int", input)
	}
	if n > *s.Max {
		return Decision{Reason: fmt.Sprintf("%d over %d", n, *s.Max)}, nil
	}
	return Decision{Allow: true}, nil
}

var keys = hmacKeys{"acme": []byte("acme-tenant-policy-key"), "other": []byte("other-tenant-policy-key")}

func doc(kind Kind, spec string) Document {
	return Document{Kind: kind, Name: "cap", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec)}
}

func mustSign(t *testing.T, d Document) SignedDocument {
	t.Helper()
	sd, err := Sign(context.Background(), keys, d)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	return sd
}

func newEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := NewEngine(keys, limitEval{KindSpend}, limitEval{KindMount})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return e
}

func TestEngineDispatchesByKind(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t)
	spend, err := e.Load(ctx, "acme", mustSign(t, doc(KindSpend, `{"max": 10}`)))
	if err != nil {
		t.Fatalf("Load spend: %v", err)
	}
	mount, err := e.Load(ctx, "acme", mustSign(t, doc(KindMount, `{"max": 2}`)))
	if err != nil {
		t.Fatalf("Load mount: %v", err)
	}
	for _, tc := range []struct {
		l     *Loaded
		in    int
		allow bool
		kind  Kind
	}{
		{spend, 5, true, KindSpend},
		{spend, 11, false, KindSpend},
		{mount, 2, true, KindMount},
		{mount, 3, false, KindMount},
	} {
		d, err := e.Evaluate(ctx, tc.l, tc.in)
		if err != nil {
			t.Fatalf("Evaluate %s(%d): %v", tc.kind, tc.in, err)
		}
		if d.Allow != tc.allow || d.Kind != tc.kind || d.Policy != "cap" {
			t.Errorf("Evaluate %s(%d) = %+v, want allow=%v", tc.kind, tc.in, d, tc.allow)
		}
	}
}

func TestSpecWhitespaceDoesNotBreakSignature(t *testing.T) {
	sd := mustSign(t, doc(KindSpend, `{"max": 10}`))
	sd.Document.Spec = json.RawMessage("{\n  \"max\":10\n}")
	if _, err := newEngine(t).Load(context.Background(), "acme", sd); err != nil {
		t.Fatalf("Load reformatted spec: %v", err)
	}
}

func TestLoadRefuses(t *testing.T) {
	ctx := context.Background()
	good := mustSign(t, doc(KindSpend, `{"max": 10}`))
	cases := map[string]struct {
		tenant string
		sd     func() SignedDocument
		want   error
	}{
		"unsigned": {"acme", func() SignedDocument {
			s := good
			s.Signature = nil
			return s
		}, ErrUnsigned},
		"no key id": {"acme", func() SignedDocument {
			s := good
			s.KeyID = ""
			return s
		}, ErrUnsigned},
		"tampered spec": {"acme", func() SignedDocument {
			s := good
			s.Document.Spec = json.RawMessage(`{"max": 1000}`)
			return s
		}, ErrBadSignature},
		"tampered kind": {"acme", func() SignedDocument {
			s := good
			s.Document.Kind = KindMount
			return s
		}, ErrBadSignature},
		"other tenant's key": {"acme", func() SignedDocument {
			d := doc(KindSpend, `{"max": 10}`)
			d.Tenant = "other"
			s := mustSign(t, d)
			s.Document.Tenant = "acme"
			return s
		}, ErrBadSignature},
		"wrong tenant": {"other", func() SignedDocument { return good }, ErrWrongTenant},
		"unknown kind": {"acme", func() SignedDocument {
			return mustSign(t, doc(KindLifecycle, `{"max": 1}`))
		}, ErrUnknownKind},
		"iam kind": {"acme", func() SignedDocument {
			return mustSign(t, doc("IAM", `{"max": 1}`))
		}, ErrIAMKind},
		"invalid spec": {"acme", func() SignedDocument {
			return mustSign(t, doc(KindSpend, `{"min": 1}`))
		}, ErrInvalidSpec},
		"no tenant": {"", func() SignedDocument { return good }, ErrTenantRequired},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l, err := newEngine(t).Load(ctx, tc.tenant, tc.sd())
			if !errors.Is(err, tc.want) {
				t.Fatalf("Load err = %v, want %v", err, tc.want)
			}
			if l != nil {
				t.Fatal("Load returned a document with an error")
			}
		})
	}
}

func TestLoadWithoutVerifierRefuses(t *testing.T) {
	e, err := NewEngine(nil, limitEval{KindSpend})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Load(context.Background(), "acme", mustSign(t, doc(KindSpend, `{"max": 1}`)))
	if !errors.Is(err, ErrNoVerifier) {
		t.Fatalf("err = %v, want ErrNoVerifier", err)
	}
}

// ownedEval, systemEval and ownedSystemEval are limitEval with a rule about
// the kind's writer.
type ownedEval struct {
	limitEval
	owner string
}

func (o ownedEval) Owner() string { return o.owner }

type systemEval struct {
	limitEval
	only bool
}

func (s systemEval) SystemOnly() bool { return s.only }

type ownedSystemEval struct{ ownedEval }

func (ownedSystemEval) SystemOnly() bool { return true }

// changingOwner names an owner until it is cleared.
type changingOwner struct {
	limitEval
	owner string
}

func (c *changingOwner) Owner() string { return c.owner }

func TestRules_AnsweredByTheRegisteredEvaluator(t *testing.T) {
	changing := &changingOwner{limitEval{"changing"}, "grants"}
	e, err := NewEngine(keys,
		limitEval{"plain"},
		ownedEval{limitEval{"owned"}, "grants"},
		systemEval{limitEval{"system"}, true},
		systemEval{limitEval{"not-system"}, false},
		ownedSystemEval{ownedEval{limitEval{"both"}, "grants"}},
		changing,
	)
	if err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(newMemResolver(), e)
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[Kind]KindRules{
		"plain":      {},
		"owned":      {Owner: "grants"},
		"system":     {SystemOnly: true},
		"not-system": {},
		"both":       {Owner: "grants", SystemOnly: true},
		"changing":   {Owner: "grants"},
	} {
		if got, err := e.Rules(kind); err != nil || got != want {
			t.Errorf("Engine.Rules(%q) = %+v, %v; want %+v", kind, got, err, want)
		}
		if got, err := st.Rules(kind); err != nil || got != want {
			t.Errorf("Store.Rules(%q) = %+v, %v; want %+v", kind, got, err, want)
		}
	}
	for kind, want := range map[Kind]error{"absent": ErrUnknownKind, "": ErrUnknownKind, "iam": ErrIAMKind} {
		if _, err := st.Rules(kind); !errors.Is(err, want) {
			t.Errorf("Rules(%q) err = %v, want %v", kind, err, want)
		}
	}
	// An owner that goes away does not open the kind to every writer.
	changing.owner = ""
	if _, err := e.Rules("changing"); !errors.Is(err, ErrOwnerRequired) {
		t.Errorf("Rules without an owner err = %v, want ErrOwnerRequired", err)
	}
}

// The document may be right, only the writer is not, so no transport may read
// these refusals as an invalid document.
func TestWriterErrorsAreNotInvalidDocuments(t *testing.T) {
	for _, err := range []error{ErrOwnedKind, ErrSystemKind} {
		if errors.Is(err, ErrInvalidDoc) {
			t.Errorf("%v is an ErrInvalidDoc", err)
		}
	}
}

func TestRegisterRefuses(t *testing.T) {
	e := newEngine(t)
	for name, tc := range map[string]struct {
		ev   Evaluator
		want error
	}{
		"duplicate":     {limitEval{KindSpend}, ErrDuplicateKind},
		"iam":           {limitEval{"authorization"}, ErrIAMKind},
		"iam any case":  {limitEval{"AuthZ"}, ErrIAMKind},
		"empty kind":    {limitEval{""}, ErrEmptyKind},
		"nil evaluator": {nil, ErrNilEvaluator},
		"no owner":      {ownedEval{limitEval{KindLifecycle}, ""}, ErrOwnerRequired},
	} {
		if err := e.Register(tc.ev); !errors.Is(err, tc.want) {
			t.Errorf("%s: Register err = %v, want %v", name, err, tc.want)
		}
	}
	if _, err := NewEngine(keys, limitEval{KindSpend}, limitEval{KindSpend}); !errors.Is(err, ErrDuplicateKind) {
		t.Errorf("NewEngine duplicate err = %v, want ErrDuplicateKind", err)
	}
	if !e.Has(KindSpend) || e.Has(KindLifecycle) {
		t.Error("Has does not match the registered kinds")
	}
}

func TestEvaluateNeedsALoadedDocument(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t)
	if _, err := e.Evaluate(ctx, &Loaded{doc: doc(KindSpend, `{"max": 1}`)}, 0); !errors.Is(err, ErrNotLoaded) {
		t.Errorf("forged Loaded err = %v, want ErrNotLoaded", err)
	}
	l, err := newEngine(t).Load(ctx, "acme", mustSign(t, doc(KindSpend, `{"max": 1}`)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(ctx, l, 0); !errors.Is(err, ErrNotLoaded) {
		t.Errorf("other engine's Loaded err = %v, want ErrNotLoaded", err)
	}
	if _, err := e.Evaluate(ctx, nil, 0); !errors.Is(err, ErrNotLoaded) {
		t.Errorf("nil Loaded err = %v, want ErrNotLoaded", err)
	}
}

func TestSignRefusesInvalidDocument(t *testing.T) {
	ctx := context.Background()
	for name, d := range map[string]Document{
		"no kind":   {Name: "x", Tenant: "acme", Spec: json.RawMessage(`{}`)},
		"no name":   {Kind: KindSpend, Tenant: "acme", Spec: json.RawMessage(`{}`)},
		"no tenant": {Kind: KindSpend, Name: "x", Spec: json.RawMessage(`{}`)},
		"no spec":   {Kind: KindSpend, Name: "x", Tenant: "acme"},
		"bad json":  {Kind: KindSpend, Name: "x", Tenant: "acme", Spec: json.RawMessage(`{`)},
	} {
		if _, err := Sign(ctx, keys, d); err == nil {
			t.Errorf("%s: Sign accepted an invalid document", name)
		}
	}
	if _, err := Sign(ctx, nil, doc(KindSpend, `{}`)); !errors.Is(err, ErrNoSigner) {
		t.Errorf("nil signer err = %v, want ErrNoSigner", err)
	}
}

// On BASE the Loaded value shared the caller's spec bytes, so writing into
// sd.Document.Spec after Load made Evaluate apply max 999 and allow 50.
func TestLoadedPolicyIgnoresCallerMutation(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t)
	sd := mustSign(t, doc(KindSpend, `{"max": 10}`))
	l, err := e.Load(ctx, "acme", sd)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if n := copy(sd.Document.Spec, `{"max":999}`); n != len(sd.Document.Spec) {
		t.Fatalf("in-place write covered %d of %d bytes", n, len(sd.Document.Spec))
	}
	d, err := e.Evaluate(ctx, l, 50)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if d.Allow {
		t.Errorf("Evaluate(50) allowed after the caller rewrote the spec; the loaded policy must keep max 10")
	}
}

func TestLoadedDocumentReturnsACopy(t *testing.T) {
	ctx := context.Background()
	e := newEngine(t)
	l, err := e.Load(ctx, "acme", mustSign(t, doc(KindSpend, `{"max": 10}`)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := l.Document()
	copy(got.Spec, `{"max":999}`)
	d, err := e.Evaluate(ctx, l, 50)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if d.Allow {
		t.Errorf("Evaluate(50) allowed after the caller rewrote Document().Spec")
	}
	if s := string(l.Document().Spec); s != `{"max": 10}` {
		t.Errorf("Document().Spec = %s, want {\"max\": 10}", s)
	}
}
