package policy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	qkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// memResolver gives each tenant its own in-memory go-qrdb KV store.
type memResolver struct {
	mu     sync.Mutex
	stores map[string]qrdbsdk.KVStore
	calls  int
}

func newMemResolver() *memResolver {
	return &memResolver{stores: make(map[string]qrdbsdk.KVStore)}
}

func (r *memResolver) Resolve(_ context.Context, tenantID string) (qrdbsdk.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	s, ok := r.stores[tenantID]
	if !ok {
		s = qrdbsdk.NewMemoryKVStore()
		r.stores[tenantID] = s
	}
	return s, nil
}

func (r *memResolver) keys(t *testing.T, tenant string) []string {
	t.Helper()
	s, _ := r.Resolve(context.Background(), tenant)
	ks, err := s.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return ks
}

func newStore(t *testing.T) (*Store, *memResolver) {
	t.Helper()
	r := newMemResolver()
	s, err := NewStore(r, newEngine(t))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s, r
}

func TestStoreNewRefusesNil(t *testing.T) {
	if _, err := NewStore(nil, newEngine(t)); err == nil {
		t.Fatal("nil resolver accepted")
	}
	if _, err := NewStore(newMemResolver(), nil); err == nil {
		t.Fatal("nil engine accepted")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	a := doc(KindSpend, `{"max":5}`)
	b := doc(KindSpend, `{"max":7}`)
	b.Name = "other"
	m := doc(KindMount, `{"max":1}`)
	for _, d := range []Document{a, b, m} {
		if err := s.Put(ctx, "acme", mustSign(t, d)); err != nil {
			t.Fatalf("Put %s/%s: %v", d.Kind, d.Name, err)
		}
	}
	got, err := s.Get(ctx, "acme", KindSpend, "cap")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if gd := got.Document(); gd.Name != "cap" || !bytes.Equal(gd.Spec, a.Spec) {
		t.Fatalf("Get returned %+v", gd)
	}
	dec, err := got.engine.Evaluate(ctx, got, 3)
	if err != nil || dec.Kind != KindSpend {
		t.Fatalf("Evaluate of a stored document: %+v, %v", dec, err)
	}
	list, err := s.List(ctx, "acme", KindSpend)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("List spend = %d documents, want 2", len(list))
	}
	names := map[string]bool{}
	for _, l := range list {
		if l.Document().Kind != KindSpend {
			t.Fatalf("List returned kind %q", l.Document().Kind)
		}
		names[l.Document().Name] = true
	}
	if !names["cap"] || !names["other"] {
		t.Fatalf("List names = %v", names)
	}
	// A newer version replaces the stored one.
	a.Version = 2
	a.Spec = json.RawMessage(`{"max":9}`)
	if err := s.Put(ctx, "acme", mustSign(t, a)); err != nil {
		t.Fatalf("Put v2: %v", err)
	}
	got, err = s.Get(ctx, "acme", KindSpend, "cap")
	if err != nil || got.Document().Version != 2 {
		t.Fatalf("Get after v2: %+v, %v", got, err)
	}
}

func TestStorePutRefusesAndStoresNothing(t *testing.T) {
	ctx := context.Background()
	unsigned := SignedDocument{Document: doc(KindSpend, `{"max":5}`)}
	tampered := mustSign(t, doc(KindSpend, `{"max":5}`))
	tampered.Document.Spec = json.RawMessage(`{"max":500}`)
	otherTenant := doc(KindSpend, `{"max":5}`)
	otherTenant.Tenant = "other"
	foreign := mustSign(t, otherTenant)
	invalid := mustSign(t, doc(KindSpend, `{}`))
	unknown := mustSign(t, doc(KindAdmission, `{"max":5}`))
	slashed := doc(KindSpend, `{"max":5}`)
	slashed.Name = "a/b"

	cases := []struct {
		name string
		sd   SignedDocument
		want error
	}{
		{"unsigned", unsigned, ErrUnsigned},
		{"tampered", tampered, ErrBadSignature},
		{"other tenant's", foreign, ErrWrongTenant},
		{"invalid spec", invalid, ErrInvalidSpec},
		{"unknown kind", unknown, ErrUnknownKind},
		{"slash in name", mustSign(t, slashed), ErrInvalidDoc},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, r := newStore(t)
			if err := s.Put(ctx, "acme", c.sd); !errors.Is(err, c.want) {
				t.Fatalf("Put = %v, want %v", err, c.want)
			}
			if ks := r.keys(t, "acme"); len(ks) != 0 {
				t.Fatalf("refused Put stored %v", ks)
			}
			if ks := r.keys(t, "other"); len(ks) != 0 {
				t.Fatalf("refused Put stored %v under the other tenant", ks)
			}
		})
	}
}

func TestStoreReadRefusesAlteredBytes(t *testing.T) {
	ctx := context.Background()
	alter := []struct {
		name string
		fn   func(t *testing.T, raw []byte) []byte
	}{
		{"spec", func(t *testing.T, raw []byte) []byte {
			var sd SignedDocument
			if err := json.Unmarshal(raw, &sd); err != nil {
				t.Fatal(err)
			}
			sd.Document.Spec = json.RawMessage(`{"max":500}`)
			out, _ := json.Marshal(sd)
			return out
		}},
		{"signature", func(t *testing.T, raw []byte) []byte {
			var sd SignedDocument
			if err := json.Unmarshal(raw, &sd); err != nil {
				t.Fatal(err)
			}
			sd.Signature[0] ^= 0xff
			out, _ := json.Marshal(sd)
			return out
		}},
		{"garbage", func(*testing.T, []byte) []byte { return []byte("not json") }},
	}
	for _, a := range alter {
		t.Run(a.name, func(t *testing.T) {
			s, r := newStore(t)
			if err := s.Put(ctx, "acme", mustSign(t, doc(KindSpend, `{"max":5}`))); err != nil {
				t.Fatalf("Put: %v", err)
			}
			kv, _ := r.Resolve(ctx, "acme")
			key := "policy/spend/cap"
			raw, err := kv.Get(ctx, key)
			if err != nil {
				t.Fatalf("raw Get: %v", err)
			}
			if err := kv.Put(ctx, key, a.fn(t, raw)); err != nil {
				t.Fatalf("raw Put: %v", err)
			}
			if l, err := s.Get(ctx, "acme", KindSpend, "cap"); err == nil || l != nil {
				t.Fatalf("Get of altered bytes = %v, %v", l, err)
			}
			if l, err := s.List(ctx, "acme", KindSpend); err == nil || l != nil {
				t.Fatalf("List with altered bytes = %v, %v", l, err)
			}
		})
	}
}

func TestStoreReadRefusesDocumentMovedToAnotherKey(t *testing.T) {
	ctx := context.Background()
	s, r := newStore(t)
	if err := s.Put(ctx, "acme", mustSign(t, doc(KindSpend, `{"max":5}`))); err != nil {
		t.Fatalf("Put: %v", err)
	}
	kv, _ := r.Resolve(ctx, "acme")
	raw, _ := kv.Get(ctx, "policy/spend/cap")
	if err := kv.Put(ctx, "policy/spend/elsewhere", raw); err != nil {
		t.Fatal(err)
	}
	if l, err := s.Get(ctx, "acme", KindSpend, "elsewhere"); err == nil || l != nil {
		t.Fatalf("Get of a moved document = %v, %v", l, err)
	}
	if l, err := s.List(ctx, "acme", KindSpend); err == nil || l != nil {
		t.Fatalf("List with a moved document = %v, %v", l, err)
	}
}

func TestStoreTenantIsolation(t *testing.T) {
	ctx := context.Background()
	s, r := newStore(t)
	if err := s.Put(ctx, "acme", mustSign(t, doc(KindSpend, `{"max":5}`))); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, err := s.Get(ctx, "other", KindSpend, "cap"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant B Get = %v, want ErrNotFound", err)
	}
	list, err := s.List(ctx, "other", KindSpend)
	if err != nil || len(list) != 0 {
		t.Fatalf("tenant B List = %v, %v", list, err)
	}
	// Tenant A's bytes copied into tenant B's store are still A's document.
	a, _ := r.Resolve(ctx, "acme")
	b, _ := r.Resolve(ctx, "other")
	raw, _ := a.Get(ctx, "policy/spend/cap")
	if err := b.Put(ctx, "policy/spend/cap", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "other", KindSpend, "cap"); !errors.Is(err, ErrWrongTenant) {
		t.Fatalf("tenant B Get of A's copied document = %v, want ErrWrongTenant", err)
	}
	if _, err := s.List(ctx, "other", KindSpend); !errors.Is(err, ErrWrongTenant) {
		t.Fatalf("tenant B List with A's copied document = %v, want ErrWrongTenant", err)
	}
}

func TestStoreStaleVersionRefused(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	v2 := doc(KindSpend, `{"max":5}`)
	v2.Version = 2
	if err := s.Put(ctx, "acme", mustSign(t, v2)); err != nil {
		t.Fatalf("Put v2: %v", err)
	}
	v1 := doc(KindSpend, `{"max":500}`)
	if err := s.Put(ctx, "acme", mustSign(t, v1)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("Put v1 over v2 = %v, want ErrStaleVersion", err)
	}
	got, err := s.Get(ctx, "acme", KindSpend, "cap")
	if err != nil || got.Document().Version != 2 || !bytes.Equal(got.Document().Spec, v2.Spec) {
		t.Fatalf("stored document after a stale Put = %+v, %v", got, err)
	}
}

// A stored document that fails verification is not overwritten: its version
// floor stays in force, and the refused write leaves the stored bytes intact.
func TestStorePutKeepsStoredDocumentThatFailsVerification(t *testing.T) {
	ctx := context.Background()
	s, r := newStore(t)
	v2 := doc(KindSpend, `{"max":5}`)
	v2.Version = 2
	if err := s.Put(ctx, "acme", mustSign(t, v2)); err != nil {
		t.Fatalf("Put v2: %v", err)
	}
	kv, _ := r.Resolve(ctx, "acme")
	raw, err := kv.Get(ctx, "policy/spend/cap")
	if err != nil {
		t.Fatal(err)
	}
	var sd SignedDocument
	if err := json.Unmarshal(raw, &sd); err != nil {
		t.Fatal(err)
	}
	sd.Signature[0] ^= 0xff
	unverifiable, _ := json.Marshal(sd)
	if err := kv.Put(ctx, "policy/spend/cap", unverifiable); err != nil {
		t.Fatal(err)
	}
	v1 := doc(KindSpend, `{"max":500}`)
	if err := s.Put(ctx, "acme", mustSign(t, v1)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("Put v1 over an unverifiable v2 = %v, want ErrBadSignature", err)
	}
	after, err := kv.Get(ctx, "policy/spend/cap")
	if err != nil || !bytes.Equal(after, unverifiable) {
		t.Fatalf("stored bytes after a refused Put changed: %v", err)
	}
}

func TestStoreAbsentIsNotFound(t *testing.T) {
	s, _ := newStore(t)
	if l, err := s.Get(context.Background(), "acme", KindSpend, "cap"); !errors.Is(err, ErrNotFound) || l != nil {
		t.Fatalf("Get absent = %v, %v, want ErrNotFound", l, err)
	}
}

// TestStoreEqualVersionOnlyForIdenticalContents pins that the version rises
// with every change: an equal-version retry of identical contents succeeds
// and an equal version with changed contents is stale.
func TestStoreEqualVersionOnlyForIdenticalContents(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	v1 := doc(KindSpend, `{"max":5}`)
	if err := s.Put(ctx, "acme", mustSign(t, v1)); err != nil {
		t.Fatalf("Put v1: %v", err)
	}
	if err := s.Put(ctx, "acme", mustSign(t, v1)); err != nil {
		t.Fatalf("identical retry at v1 = %v, want nil", err)
	}
	changed := doc(KindSpend, `{"max":500}`)
	if err := s.Put(ctx, "acme", mustSign(t, changed)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("changed contents at v1 = %v, want ErrStaleVersion", err)
	}
	got, err := s.Get(ctx, "acme", KindSpend, "cap")
	if err != nil || !bytes.Equal(got.Document().Spec, v1.Spec) {
		t.Fatalf("stored document = %+v, %v", got, err)
	}
}

// TestStoreEqualVersionIgnoresMemberOrder pins that a document read back
// through a transport that re-encodes its spec with sorted keys (MCP) is
// accepted as the same contents at the same revision, while two integers
// that only a float64 would confuse still differ.
func TestStoreEqualVersionIgnoresMemberOrder(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	v1 := doc(KindSpend, `{"max":5,"after":{"z":1,"a":9007199254740993}}`)
	if err := s.Put(ctx, "acme", mustSign(t, v1)); err != nil {
		t.Fatalf("Put v1: %v", err)
	}
	reordered := doc(KindSpend, `{ "after":{"a":9007199254740993,"z":1}, "max":5 }`)
	if err := s.Put(ctx, "acme", mustSign(t, reordered)); err != nil {
		t.Fatalf("the same spec with its members reordered at v1 = %v, want nil", err)
	}
	rounded := doc(KindSpend, `{"max":5,"after":{"z":1,"a":9007199254740992}}`)
	if err := s.Put(ctx, "acme", mustSign(t, rounded)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("a different integer at v1 = %v, want ErrStaleVersion", err)
	}
}

// TestStoreEqualVersionRefusesAmbiguousNames pins that a same-revision retry
// cannot change the decision by reordering members whose names collide under
// the case-insensitive matching an evaluator's struct decoding applies: the
// retry is refused and the stored document still decides as before.
func TestStoreEqualVersionRefusesAmbiguousNames(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	v1 := doc(KindSpend, `{"max":5,"Max":500}`)
	if err := s.Put(ctx, "acme", mustSign(t, v1)); err != nil {
		t.Fatalf("Put v1: %v", err)
	}
	before, err := s.Evaluate(ctx, "acme", KindSpend, "cap", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{`{"Max":500,"max":5}`, `{"MAX":5,"max":500}`, `{"max":5,"max":500}`} {
		retry := doc(KindSpend, spec)
		if err := s.Put(ctx, "acme", mustSign(t, retry)); !errors.Is(err, ErrInvalidSpec) {
			t.Fatalf("same-revision retry %s = %v, want ErrInvalidSpec", spec, err)
		}
		after, err := s.Evaluate(ctx, "acme", KindSpend, "cap", 100)
		if err != nil || after.Allow != before.Allow {
			t.Fatalf("decision after refused retry %s = %+v, %v; before %+v", spec, after, err, before)
		}
	}
	nested := doc(KindSpend, `{"max":5,"after":[{"k":1,"\u212a":2}]}`)
	nested.Name = "nested"
	if _, err := canonicalSpec(nested.Spec); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("nested Kelvin-sign collision = %v, want ErrInvalidSpec", err)
	}
}

// TestStoreReadRefusesStoredNonObjectSpec pins that the JSON-object rule
// holds on the shared load path: a correctly signed document already in
// storage whose spec is null (or any non-object) is refused on read, list
// and evaluation, never decoded into an evaluator's zero value.
func TestStoreReadRefusesStoredNonObjectSpec(t *testing.T) {
	ctx := context.Background()
	for _, spec := range []string{`null`, `[]`, `7`, `"x"`} {
		t.Run(spec, func(t *testing.T) {
			s, r := newStore(t)
			raw, err := json.Marshal(mustSign(t, doc(KindSpend, spec)))
			if err != nil {
				t.Fatal(err)
			}
			kv, _ := r.Resolve(ctx, "acme")
			if err := kv.Put(ctx, "policy/spend/cap", raw); err != nil {
				t.Fatalf("raw Put: %v", err)
			}
			if l, err := s.Get(ctx, "acme", KindSpend, "cap"); !errors.Is(err, ErrInvalidDoc) || l != nil {
				t.Fatalf("Get of a signed %s spec = %v, %v; want ErrInvalidDoc", spec, l, err)
			}
			if l, err := s.List(ctx, "acme", KindSpend); err == nil || l != nil {
				t.Fatalf("List with a signed %s spec = %v, %v", spec, l, err)
			}
			if d, err := s.Evaluate(ctx, "acme", KindSpend, "cap", 3); !errors.Is(err, ErrInvalidDoc) {
				t.Fatalf("Evaluate of a signed %s spec = %+v, %v; want ErrInvalidDoc", spec, d, err)
			}
		})
	}
}

// TestStorePutRepairsStoredInvalidSpec pins the repair path for a signed
// document whose spec no longer loads: only a verified envelope at the next
// revision replaces it, and its spec is never readable.
func TestStorePutRepairsStoredInvalidSpec(t *testing.T) {
	ctx := context.Background()
	s, r := newStore(t)
	kv, _ := r.Resolve(ctx, "acme")
	signedNull := mustSign(t, doc(KindSpend, `null`))
	raw, err := json.Marshal(signedNull)
	if err != nil {
		t.Fatal(err)
	}
	if err := kv.Put(ctx, "policy/spend/cap", raw); err != nil {
		t.Fatal(err)
	}
	same := doc(KindSpend, `{"max":5}`)
	if err := s.Put(ctx, "acme", mustSign(t, same)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("repair at the stored revision = %v, want ErrStaleVersion", err)
	}
	skip := doc(KindSpend, `{"max":5}`)
	skip.Version = 3
	if err := s.Put(ctx, "acme", mustSign(t, skip)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("repair skipping a revision = %v, want ErrStaleVersion", err)
	}
	if _, err := s.Get(ctx, "acme", KindSpend, "cap"); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("Get of the unrepaired document = %v, want ErrInvalidSpec", err)
	}

	// A stored envelope that does not verify is kept, even at the next revision.
	tampered := signedNull
	tampered.Signature = append([]byte(nil), signedNull.Signature...)
	tampered.Signature[0] ^= 0xff
	bad, _ := json.Marshal(tampered)
	if err := kv.Put(ctx, "policy/spend/cap", bad); err != nil {
		t.Fatal(err)
	}
	next := doc(KindSpend, `{"max":5}`)
	next.Version = 2
	if err := s.Put(ctx, "acme", mustSign(t, next)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("repair over an unverifiable envelope = %v, want ErrBadSignature", err)
	}
	// A verified envelope stored under another document's key is kept.
	moved := doc(KindSpend, `null`)
	moved.Name = "other"
	movedRaw, _ := json.Marshal(mustSign(t, moved))
	if err := kv.Put(ctx, "policy/spend/cap", movedRaw); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "acme", mustSign(t, next)); !errors.Is(err, ErrInvalidDoc) {
		t.Fatalf("repair over a moved envelope = %v, want ErrInvalidDoc", err)
	}

	if err := kv.Put(ctx, "policy/spend/cap", raw); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "acme", mustSign(t, next)); err != nil {
		t.Fatalf("repair at the next revision = %v, want nil", err)
	}
	got, err := s.Get(ctx, "acme", KindSpend, "cap")
	if err != nil || got.Document().Version != 2 || !bytes.Equal(got.Document().Spec, next.Spec) {
		t.Fatalf("repaired document = %+v, %v", got, err)
	}
	if l, err := s.List(ctx, "acme", KindSpend); err != nil || len(l) != 1 {
		t.Fatalf("List after repair = %v, %v", l, err)
	}
}

// TestStoreChangeCarriesTheRevisionItRead pins that an editor who read
// revision 1 cannot replace an intervening revision 2 by writing 3: a change
// must name the stored revision plus one.
func TestStoreChangeCarriesTheRevisionItRead(t *testing.T) {
	ctx := context.Background()
	s, err := NewStore(fixedResolver{kv: qrdbsdk.NewMemoryKVStore()}, newEngine(t))
	if err != nil {
		t.Fatal(err)
	}
	v := func(n uint64, spec string) SignedDocument {
		d := doc(KindSpend, spec)
		d.Version = n
		return mustSign(t, d)
	}
	if err := s.Put(ctx, "acme", v(1, `{"max":1}`)); err != nil {
		t.Fatalf("Put v1: %v", err)
	}
	if err := s.Put(ctx, "acme", v(2, `{"max":2}`)); err != nil {
		t.Fatalf("Put v2 (read v1): %v", err)
	}
	// An editor that read v2 elsewhere cannot skip to v4.
	if err := s.Put(ctx, "acme", v(4, `{"max":4}`)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("Put v4 over v2 = %v, want ErrStaleVersion", err)
	}
	if err := s.Put(ctx, "acme", v(3, `{"max":3}`)); err != nil {
		t.Fatalf("Put v3 (read v2): %v", err)
	}
	got, err := s.Get(ctx, "acme", KindSpend, "cap")
	if err != nil || got.Document().Version != 3 {
		t.Fatalf("stored = %+v, %v; want v3", got, err)
	}
}

// rotatingKey is the 32-byte HMAC key of a tenant's key generation gen. A
// key under 14 bytes (112 bits) panics under GODEBUG=fips140=only, and the
// scoped FIPS gate runs this package.
func rotatingKey(tenant, gen string) []byte {
	k := sha256.Sum256([]byte(tenant + "/" + gen))
	return k[:]
}

// rotatingKeys signs with the key generation gen and verifies any
// generation, as a tenant key does across a rotation.
type rotatingKeys struct{ gen string }

func (k rotatingKeys) Sign(_ context.Context, tenant string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, rotatingKey(tenant, k.gen))
	m.Write(payload)
	return k.gen, m.Sum(nil), nil
}

func (rotatingKeys) Verify(_ context.Context, tenant, keyID string, payload, sig []byte) error {
	m := hmac.New(sha256.New, rotatingKey(tenant, keyID))
	m.Write(payload)
	if !hmac.Equal(m.Sum(nil), sig) {
		return errors.New("mismatch")
	}
	return nil
}

// TestStoreReSignReplacesTheEnvelope pins key rotation: the same revision
// with the same contents, signed by the new key, replaces the stored
// envelope instead of reporting success and keeping the old signature.
func TestStoreReSignReplacesTheEnvelope(t *testing.T) {
	ctx := context.Background()
	mem := qrdbsdk.NewMemoryKVStore()
	engine, err := NewEngine(rotatingKeys{}, limitEval{KindSpend})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(fixedResolver{kv: mem}, engine)
	if err != nil {
		t.Fatal(err)
	}
	signAs := func(gen string) SignedDocument {
		sd, err := Sign(ctx, rotatingKeys{gen: gen}, doc(KindSpend, `{"max":1}`))
		if err != nil {
			t.Fatal(err)
		}
		return sd
	}
	if err := s.Put(ctx, "acme", signAs("old")); err != nil {
		t.Fatalf("Put signed by old: %v", err)
	}
	if err := s.Put(ctx, "acme", signAs("new")); err != nil {
		t.Fatalf("Put re-signed by new: %v", err)
	}
	raw, err := mem.Get(ctx, storeKey(KindSpend, "cap"))
	if err != nil {
		t.Fatal(err)
	}
	var stored SignedDocument
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.KeyID != "new" {
		t.Fatalf("stored key ID = %q, want the re-signed envelope's", stored.KeyID)
	}
}

// racingKV runs before once, just before the first guarded write, standing
// in for a concurrent writer that commits between the read and the write.
type racingKV struct {
	qkvstore.AtomicKVStore
	before func()
	ran    bool
}

func (r *racingKV) race() {
	if !r.ran {
		r.ran = true
		r.before()
	}
}

func (r *racingKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	r.race()
	return r.AtomicKVStore.PutIfAbsent(ctx, key, value)
}

func (r *racingKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	r.race()
	return r.AtomicKVStore.CompareAndSwap(ctx, key, expected, next)
}

type fixedResolver struct{ kv qrdbsdk.KVStore }

func (f fixedResolver) Resolve(context.Context, string) (qrdbsdk.KVStore, error) { return f.kv, nil }

// TestStoreConcurrentWriteLosesAsStale pins that a write is guarded against
// the record it read: when another writer commits a newer version in
// between, the older write is refused and the newer one is kept, on both
// creation and replacement.
func TestStoreConcurrentWriteLosesAsStale(t *testing.T) {
	ctx := context.Background()
	for _, existing := range []bool{false, true} {
		var mem qkvstore.AtomicKVStore = qrdbsdk.NewMemoryKVStore()
		kv := &racingKV{AtomicKVStore: mem}
		s, err := NewStore(fixedResolver{kv: kv}, newEngine(t))
		if err != nil {
			t.Fatal(err)
		}
		if existing {
			kv.ran = true
			if err := s.Put(ctx, "acme", mustSign(t, doc(KindSpend, `{"max":1}`))); err != nil {
				t.Fatalf("Put v1: %v", err)
			}
			kv.ran = false
		}
		newer := doc(KindSpend, `{"max":9}`)
		newer.Version = 3
		kv.before = func() {
			raw, _ := json.Marshal(mustSign(t, newer))
			if err := mem.Put(ctx, storeKey(KindSpend, "cap"), raw); err != nil {
				t.Fatalf("concurrent write: %v", err)
			}
		}
		older := doc(KindSpend, `{"max":5}`)
		older.Version = 2
		if err := s.Put(ctx, "acme", mustSign(t, older)); !errors.Is(err, ErrStaleVersion) {
			t.Fatalf("existing=%v: racing Put = %v, want ErrStaleVersion", existing, err)
		}
		got, err := s.Get(ctx, "acme", KindSpend, "cap")
		if err != nil || got.Document().Version != 3 {
			t.Fatalf("existing=%v: stored = %+v, %v, want the concurrent v3", existing, got, err)
		}
	}
}

// plainKV hides the atomic verbs of a store.
type plainKV struct{ qrdbsdk.KVStore }

func TestStoreRefusesStoreWithoutAtomicWrites(t *testing.T) {
	s, err := NewStore(fixedResolver{kv: plainKV{qrdbsdk.NewMemoryKVStore()}}, newEngine(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(context.Background(), "acme", mustSign(t, doc(KindSpend, `{"max":1}`))); !errors.Is(err, qkvstore.ErrAtomicWriteUnsupported) {
		t.Fatalf("Put on a non-atomic store = %v", err)
	}
}

func TestStoreRefusesKindBeforeStoreCall(t *testing.T) {
	ctx := context.Background()
	for _, k := range []Kind{Kind("iam"), Kind("permission"), KindAdmission, Kind("")} {
		s, r := newStore(t)
		if _, err := s.Get(ctx, "acme", k, "cap"); err == nil {
			t.Fatalf("Get kind %q accepted", k)
		}
		if _, err := s.List(ctx, "acme", k); err == nil {
			t.Fatalf("List kind %q accepted", k)
		}
		if r.calls != 0 {
			t.Fatalf("kind %q reached the store", k)
		}
	}
	s, r := newStore(t)
	if _, err := s.Get(ctx, "acme", Kind("iam"), "cap"); !errors.Is(err, ErrIAMKind) {
		t.Fatalf("Get iam = %v, want ErrIAMKind", err)
	}
	if _, err := s.Get(ctx, "acme", KindAdmission, "cap"); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("Get admission = %v, want ErrUnknownKind", err)
	}
	if _, err := s.Get(ctx, "", KindSpend, "cap"); !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("Get without tenant = %v, want ErrTenantRequired", err)
	}
	if r.calls != 0 {
		t.Fatal("a refused read reached the store")
	}
}
