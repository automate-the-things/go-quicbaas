// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package profile

import (
	"context"
	"errors"
	"slices"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

func passes(context.Context, *orchestration.JobContext, orchestration.ReviewCriterion) (orchestration.ValidationResult, error) {
	return orchestration.ValidationResult{}, nil
}

// TestRegister_OncePerProcess proves a restart registers nothing twice (the
// engine's registry refuses a duplicate) and keeps the first outcome.
func TestRegister_OncePerProcess(t *testing.T) {
	r := Registrations{Validators: map[string]orchestration.ValidatorFunc{"profile_test_once": passes}}
	for i := range 2 {
		if err := Register("profile-test-once", r); err != nil {
			t.Fatalf("Register call %d: %v", i+1, err)
		}
	}
	// The kind really is in the engine's registry: another profile that
	// claims it is refused, on every call.
	for i := range 2 {
		err := Register("profile-test-rival", r)
		var refused *RegistrationError
		if !errors.As(err, &refused) {
			t.Fatalf("rival Register call %d = %v, want *RegistrationError", i+1, err)
		}
		if refused.Profile != "profile-test-rival" || refused.Component != "validator profile_test_once" || refused.Cause == nil {
			t.Errorf("rival refusal = %+v", refused)
		}
	}
}

func TestRegister_RefusesEmptyName(t *testing.T) {
	var want *NameRequiredError
	if err := Register("", Registrations{}); !errors.As(err, &want) {
		t.Fatalf("Register with no name = %v, want *NameRequiredError", err)
	}
}

func newTestRecords(t *testing.T) *Records {
	t.Helper()
	r, err := NewRecords(qrdbsdk.NewMemoryKVStore())
	if err != nil {
		t.Fatalf("NewRecords: %v", err)
	}
	return r
}

func TestRecords_AddIsIdempotent(t *testing.T) {
	r := newTestRecords(t)
	for _, name := range []string{"sdlc", "ops", "sdlc"} {
		if err := r.Add(t.Context(), name); err != nil {
			t.Fatalf("Add(%q): %v", name, err)
		}
	}
	names, err := r.Names(t.Context())
	if err != nil || !slices.Equal(names, []string{"ops", "sdlc"}) {
		t.Fatalf("Names = %v, %v; want [ops sdlc]", names, err)
	}
	var want *NameRequiredError
	if err := r.Add(t.Context(), ""); !errors.As(err, &want) {
		t.Errorf("Add with no name = %v, want *NameRequiredError", err)
	}
}

func TestRecords_AddRefusesACollision(t *testing.T) {
	r := newTestRecords(t)
	if _, err := r.dao.SaveIfAbsent(t.Context(), &record{ID: recordID("sdlc"), Name: "other"}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var collision *RecordCollisionError
	if err := r.Add(t.Context(), "sdlc"); !errors.As(err, &collision) || collision.HeldBy != "other" {
		t.Fatalf("Add over another profile's slot = %v, want *RecordCollisionError held by other", err)
	}
}

func TestRecords_CheckComposed(t *testing.T) {
	r := newTestRecords(t)
	if err := r.CheckComposed(t.Context(), nil); err != nil {
		t.Fatalf("an empty store refused a node with no profile: %v", err)
	}
	if err := r.Add(t.Context(), "sdlc"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := r.CheckComposed(t.Context(), []string{"ops", "sdlc"}); err != nil {
		t.Errorf("a node composed with the recorded profile was refused: %v", err)
	}
	var missing *ProfileNotComposedError
	if err := r.CheckComposed(t.Context(), []string{"ops"}); !errors.As(err, &missing) || !slices.Equal(missing.Profiles, []string{"sdlc"}) {
		t.Errorf("CheckComposed without sdlc = %v, want *ProfileNotComposedError naming it", err)
	}
}

// failingPages is a DAO whose listing fails, or counts more than it returns.
type failingPages struct {
	qrdbsdk.GenericDAO[*record]
	err   error
	total int
}

func (f failingPages) ForEachPage(_ context.Context, _ qrdbsdk.PageQuery, fn qrdbsdk.PagerFunc[*record]) error {
	if f.err != nil {
		return f.err
	}
	return fn(qrdbsdk.PageResult[*record]{Total: f.total})
}

// TestRecords_CheckComposedFailsClosed proves records that cannot be read
// refuse the node: an unreadable store does not prove no profile is missing.
func TestRecords_CheckComposedFailsClosed(t *testing.T) {
	cause := errors.New("store down")
	if err := (&Records{dao: failingPages{err: cause}}).CheckComposed(t.Context(), nil); !errors.Is(err, cause) {
		t.Errorf("CheckComposed over a failing store = %v, want its cause", err)
	}
	var unreadable *UnreadableRecordsError
	if err := (&Records{dao: failingPages{total: 1}}).CheckComposed(t.Context(), nil); !errors.As(err, &unreadable) {
		t.Errorf("CheckComposed over a dropped record = %v, want *UnreadableRecordsError", err)
	}
}
