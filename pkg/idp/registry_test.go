package idp

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
	"github.com/jeremyhahn/go-quicbaas/pkg/idp/idptest"
)

func TestRegistry_RegisterAndLookup(t *testing.T) {
	r := NewRegistry()
	p := idptest.New("token")
	if err := r.Register("idptest", p); err != nil {
		t.Fatalf("Register: %v", err)
	}
	got, err := r.Lookup("idptest")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got != idpv1.IdentityProviderServer(p) {
		t.Fatalf("Lookup returned %v, want the registered provider", got)
	}
	if kinds := r.Kinds(); !slices.Equal(kinds, []string{"idptest"}) {
		t.Fatalf("Kinds = %v, want [idptest]", kinds)
	}
}

func TestRegistry_DuplicateKind(t *testing.T) {
	r := NewRegistry()
	first := idptest.New("token")
	if err := r.Register("okta", first); err != nil {
		t.Fatalf("Register: %v", err)
	}
	err := r.Register("okta", idptest.New("other"))
	var dup *DuplicateKindError
	if !errors.As(err, &dup) || dup.Kind != "okta" {
		t.Fatalf("second Register = %v, want *DuplicateKindError for okta", err)
	}
	got, err := r.Lookup("okta")
	if err != nil || got != idpv1.IdentityProviderServer(first) {
		t.Fatalf("after a refused Register, Lookup = %v, %v; want the first provider", got, err)
	}
}

func TestRegistry_UnknownKind(t *testing.T) {
	r := NewRegistry()
	if err := r.Register("okta", idptest.New("token")); err != nil {
		t.Fatalf("Register: %v", err)
	}
	for _, kind := range []string{"", "OKTA", "okta2", "idptest"} {
		p, err := r.Lookup(kind)
		var unknown *UnknownKindError
		if !errors.As(err, &unknown) || unknown.Kind != kind {
			t.Errorf("Lookup(%q) = %v, want *UnknownKindError", kind, err)
		}
		if p != nil {
			t.Errorf("Lookup(%q) returned provider %v with its error", kind, p)
		}
	}
}

func TestRegistry_InvalidKind(t *testing.T) {
	for _, kind := range []string{"", "Okta", "1okta", "-okta", "ok ta", "ok_ta", "okta/x", strings.Repeat("a", 64)} {
		r := NewRegistry()
		err := r.Register(kind, idptest.New("token"))
		var invalid *InvalidKindError
		if !errors.As(err, &invalid) {
			t.Errorf("Register(%q) = %v, want *InvalidKindError", kind, err)
		}
		if len(r.Kinds()) != 0 {
			t.Errorf("Register(%q) was refused but registered %v", kind, r.Kinds())
		}
	}
	r := NewRegistry()
	for _, kind := range []string{"okta", "a", "azure-ad", "p2", strings.Repeat("a", 63)} {
		if err := r.Register(kind, idptest.New("token")); err != nil {
			t.Errorf("Register(%q) = %v, want accepted", kind, err)
		}
	}
}

func TestRegistry_NilProvider(t *testing.T) {
	var typedNil *idptest.Provider
	for name, p := range map[string]idpv1.IdentityProviderServer{"nil": nil, "typed nil": typedNil} {
		r := NewRegistry()
		err := r.Register("okta", p)
		var nilErr *NilProviderError
		if !errors.As(err, &nilErr) {
			t.Errorf("Register(%s) = %v, want *NilProviderError", name, err)
		}
		if _, err := r.Lookup("okta"); err == nil {
			t.Errorf("Register(%s) was refused but Lookup found a provider", name)
		}
	}
}

// TestRegistry_ConcurrentRegister registers one kind from many goroutines:
// exactly one wins and every other gets *DuplicateKindError.
func TestRegistry_ConcurrentRegister(t *testing.T) {
	r := NewRegistry()
	const n = 32
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = r.Register("okta", idptest.New(fmt.Sprintf("token-%d", i)))
			_, _ = r.Lookup("okta")
			_ = r.Kinds()
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		var dup *DuplicateKindError
		switch {
		case err == nil:
			won++
		case !errors.As(err, &dup):
			t.Errorf("Register = %v, want nil or *DuplicateKindError", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d concurrent Register calls succeeded, want 1", won)
	}
}
