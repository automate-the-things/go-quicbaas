// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package server

import (
	"context"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// recordingUserServicer records which delegate methods were invoked so the
// proxy tests can assert per-call resolution and argument passthrough.
type recordingUserServicer struct {
	qrdbsdk.UserServicer

	calls []string
	user  *qrdbsdk.User
}

func (r *recordingUserServicer) GetUserByUsername(_ context.Context, tenantID, username string) (*qrdbsdk.User, error) {
	r.calls = append(r.calls, "GetUserByUsername:"+tenantID+":"+username)
	return r.user, nil
}

func (r *recordingUserServicer) GetUserByEmail(_ context.Context, tenantID, email string) (*qrdbsdk.User, error) {
	r.calls = append(r.calls, "GetUserByEmail:"+tenantID+":"+email)
	return r.user, nil
}

func (r *recordingUserServicer) GetUser(_ context.Context, id uint64) (*qrdbsdk.User, error) {
	r.calls = append(r.calls, "GetUser")
	return r.user, nil
}

func (r *recordingUserServicer) DeleteUser(_ context.Context, id uint64) error {
	r.calls = append(r.calls, "DeleteUser")
	return nil
}

// recordingUserAuthFactorServicer records delegate invocations for the
// auth-factor proxy tests.
type recordingUserAuthFactorServicer struct {
	calls  []string
	factor *qrdbsdk.AuthFactor
}

func (r *recordingUserAuthFactorServicer) Add(_ context.Context, userID uint64, factor *qrdbsdk.AuthFactor) error {
	r.calls = append(r.calls, "Add")
	return nil
}

func (r *recordingUserAuthFactorServicer) List(_ context.Context, userID uint64) ([]*qrdbsdk.AuthFactor, error) {
	r.calls = append(r.calls, "List")
	return []*qrdbsdk.AuthFactor{r.factor}, nil
}

func (r *recordingUserAuthFactorServicer) Get(_ context.Context, factorID string) (*qrdbsdk.AuthFactor, error) {
	r.calls = append(r.calls, "Get")
	return r.factor, nil
}

func (r *recordingUserAuthFactorServicer) LookupByCredentialKey(_ context.Context, t qrdbsdk.AuthFactorType, key []byte) (*qrdbsdk.AuthFactor, error) {
	r.calls = append(r.calls, "LookupByCredentialKey")
	return r.factor, nil
}

func (r *recordingUserAuthFactorServicer) Remove(_ context.Context, factorID string, force bool) error {
	r.calls = append(r.calls, "Remove")
	return nil
}

func (r *recordingUserAuthFactorServicer) Rotate(_ context.Context, oldID string, newFactor *qrdbsdk.AuthFactor) error {
	r.calls = append(r.calls, "Rotate")
	return nil
}

func (r *recordingUserAuthFactorServicer) Relabel(_ context.Context, factorID string, label string) error {
	r.calls = append(r.calls, "Relabel")
	return nil
}

func (r *recordingUserAuthFactorServicer) MarkUsed(_ context.Context, factorID string, ts time.Time) error {
	r.calls = append(r.calls, "MarkUsed")
	return nil
}

// TestQRDBUserServicerProxy_UnavailableFailsClosed proves every proxy method
// fails closed with the typed unavailability error while the embedded node is
// absent or sealed (resolver returns nil), instead of panicking on a nil
// servicer — the seal-enabled boot window.
func TestQRDBUserServicerProxy_UnavailableFailsClosed(t *testing.T) {
	ctx := context.Background()
	p := &qrdbUserServicerProxy{resolve: func() qrdbsdk.UserServicer { return nil }}

	var unavailable *QRDBUserServiceUnavailableError

	if _, err := p.GetUserByUsername(ctx, "system", "admin"); !errors.As(err, &unavailable) {
		t.Fatalf("GetUserByUsername: expected QRDBUserServiceUnavailableError, got %v", err)
	}
	if unavailable.Surface != "user" {
		t.Fatalf("expected user surface, got %q", unavailable.Surface)
	}
	if _, err := p.GetUser(ctx, 1); !errors.As(err, &unavailable) {
		t.Fatalf("GetUser: expected unavailability error, got %v", err)
	}
	if _, err := p.GetUserByEmail(ctx, "system", "admin@example.com"); !errors.As(err, &unavailable) {
		t.Fatalf("GetUserByEmail: expected unavailability error, got %v", err)
	}
	if _, err := p.CreateUser(ctx, &qrdbsdk.CreateUserRequest{}); !errors.As(err, &unavailable) {
		t.Fatalf("CreateUser: expected unavailability error, got %v", err)
	}
	if _, err := p.UserByCertThumbprint(ctx, "tp"); !errors.As(err, &unavailable) {
		t.Fatalf("UserByCertThumbprint: expected unavailability error, got %v", err)
	}
	if _, err := p.AddCertBinding(ctx, 1, "tp", 0); !errors.As(err, &unavailable) {
		t.Fatalf("AddCertBinding: expected unavailability error, got %v", err)
	}
	if _, err := p.UpdateUser(ctx, &qrdbsdk.UpdateUserRequest{}); !errors.As(err, &unavailable) {
		t.Fatalf("UpdateUser: expected unavailability error, got %v", err)
	}
	if err := p.DeleteUser(ctx, 1); !errors.As(err, &unavailable) {
		t.Fatalf("DeleteUser: expected unavailability error, got %v", err)
	}
	if _, err := p.ListUsers(ctx, &qrdbsdk.ListUsersRequest{}); !errors.As(err, &unavailable) {
		t.Fatalf("ListUsers: expected unavailability error, got %v", err)
	}
	if err := p.EnableUser(ctx, 1); !errors.As(err, &unavailable) {
		t.Fatalf("EnableUser: expected unavailability error, got %v", err)
	}
	if err := p.DisableUser(ctx, 1); !errors.As(err, &unavailable) {
		t.Fatalf("DisableUser: expected unavailability error, got %v", err)
	}

	// A nil resolver (zero-value proxy) must also fail closed.
	zero := &qrdbUserServicerProxy{}
	if _, err := zero.GetUser(ctx, 1); !errors.As(err, &unavailable) {
		t.Fatalf("zero-value proxy: expected unavailability error, got %v", err)
	}
}

// TestQRDBUserServicerProxy_ResolvesPerCall proves the proxy resolves the
// delegate on every call, so a servicer that becomes available AFTER
// registration (post-Unseal) starts serving without re-registration.
func TestQRDBUserServicerProxy_ResolvesPerCall(t *testing.T) {
	ctx := context.Background()

	var live *recordingUserServicer // nil until "unseal"
	p := &qrdbUserServicerProxy{resolve: func() qrdbsdk.UserServicer {
		if live == nil {
			return nil
		}
		return live
	}}

	// Sealed window: fail closed.
	if _, err := p.GetUserByUsername(ctx, "system", "admin"); err == nil {
		t.Fatal("expected failure while servicer is unavailable")
	}

	// "Unseal": the same registered proxy now serves.
	live = &recordingUserServicer{user: &qrdbsdk.User{ID: 42, Username: "admin"}}
	u, err := p.GetUserByUsername(ctx, "system", "admin")
	if err != nil {
		t.Fatalf("post-unseal lookup failed: %v", err)
	}
	if u.ID != 42 {
		t.Fatalf("expected user 42, got %+v", u)
	}
	if len(live.calls) != 1 || live.calls[0] != "GetUserByUsername:system:admin" {
		t.Fatalf("expected delegated call with passthrough args, got %v", live.calls)
	}

	// The email login key resolves through the same live delegate.
	if _, err := p.GetUserByEmail(ctx, "system", "admin@example.com"); err != nil {
		t.Fatalf("post-unseal email lookup failed: %v", err)
	}
	if len(live.calls) != 2 || live.calls[1] != "GetUserByEmail:system:admin@example.com" {
		t.Fatalf("expected delegated email lookup with passthrough args, got %v", live.calls)
	}
}

// TestQRDBUserAuthFactorServicerProxy_UnavailableFailsClosed proves every
// auth-factor proxy method fails closed with the typed unavailability error
// while the node servicer is absent.
func TestQRDBUserAuthFactorServicerProxy_UnavailableFailsClosed(t *testing.T) {
	ctx := context.Background()
	p := &qrdbUserAuthFactorServicerProxy{resolve: func() qrdbsdk.UserAuthFactorServicer { return nil }}

	var unavailable *QRDBUserServiceUnavailableError

	if err := p.Add(ctx, 1, &qrdbsdk.AuthFactor{}); !errors.As(err, &unavailable) {
		t.Fatalf("Add: expected QRDBUserServiceUnavailableError, got %v", err)
	}
	if unavailable.Surface != "user_authfactor" {
		t.Fatalf("expected user_authfactor surface, got %q", unavailable.Surface)
	}
	if _, err := p.List(ctx, 1); !errors.As(err, &unavailable) {
		t.Fatalf("List: expected unavailability error, got %v", err)
	}
	if _, err := p.ListStrict(ctx, 1); !errors.As(err, &unavailable) {
		t.Fatalf("ListStrict: expected unavailability error, got %v", err)
	}
	if active, err := p.HasActiveFactor(ctx, 1); !errors.As(err, &unavailable) || active {
		t.Fatalf("HasActiveFactor: expected (false, unavailability error), got (%v, %v)", active, err)
	}
	if _, err := p.Get(ctx, "f1"); !errors.As(err, &unavailable) {
		t.Fatalf("Get: expected unavailability error, got %v", err)
	}
	if _, err := p.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, []byte{1}); !errors.As(err, &unavailable) {
		t.Fatalf("LookupByCredentialKey: expected unavailability error, got %v", err)
	}
	if err := p.Remove(ctx, "f1", false); !errors.As(err, &unavailable) {
		t.Fatalf("Remove: expected unavailability error, got %v", err)
	}
	if err := p.Rotate(ctx, "f1", &qrdbsdk.AuthFactor{}); !errors.As(err, &unavailable) {
		t.Fatalf("Rotate: expected unavailability error, got %v", err)
	}
	if err := p.Relabel(ctx, "f1", "x"); !errors.As(err, &unavailable) {
		t.Fatalf("Relabel: expected unavailability error, got %v", err)
	}
	if err := p.MarkUsed(ctx, "f1", time.Now()); !errors.As(err, &unavailable) {
		t.Fatalf("MarkUsed: expected unavailability error, got %v", err)
	}
}

// TestQRDBUserAuthFactorServicerProxy_ListStrict pins go-quicbaas#2992: the
// proxy forwards a strict enumeration when the node service offers one and
// otherwise refuses, never falling back to the lenient List.
func TestQRDBUserAuthFactorServicerProxy_ListStrict(t *testing.T) {
	ctx := context.Background()

	lenient := &recordingUserAuthFactorServicer{factor: &qrdbsdk.AuthFactor{ID: "f1", UserID: 42}}
	p := &qrdbUserAuthFactorServicerProxy{resolve: func() qrdbsdk.UserAuthFactorServicer { return lenient }}
	if got, err := p.ListStrict(ctx, 42); !errors.Is(err, iam.ErrStrictFactorListingUnavailable) || got != nil {
		t.Fatalf("ListStrict over a lenient service = (%v, %v), want ErrStrictFactorListingUnavailable", got, err)
	}

	// The delegate's List answers a partial list with a nil error, as a
	// lenient List does over an unreadable factor; only its ListStrict
	// reports the failure. A proxy that called List would return the partial
	// list instead of the sentinel.
	strict := &divergentStrictFactorServicer{
		recordingUserAuthFactorServicer: &recordingUserAuthFactorServicer{factor: &qrdbsdk.AuthFactor{ID: "f1", UserID: 42}},
	}
	p = &qrdbUserAuthFactorServicerProxy{resolve: func() qrdbsdk.UserAuthFactorServicer { return strict }}
	got, err := p.ListStrict(ctx, 42)
	if !errors.Is(err, errDivergentStrictList) || got != nil {
		t.Fatalf("ListStrict over a strict service = (%+v, %v), want the delegate's strict error", got, err)
	}
	if strict.strictCalls != 1 {
		t.Fatalf("delegate ListStrict calls = %d, want 1", strict.strictCalls)
	}

	// A strict enumeration that succeeds arrives whole: every factor in
	// order, for the caller's user and tenant.
	bound := &qrdbsdk.AuthFactor{ID: "bound", UserID: 42, SPKICredential: []byte("spki-bound")}
	superseded := &qrdbsdk.AuthFactor{ID: "superseded", UserID: 42, SPKICredential: []byte("spki-superseded")}
	complete := &completeStrictFactorServicer{
		recordingUserAuthFactorServicer: &recordingUserAuthFactorServicer{factor: bound},
		factors:                         []*qrdbsdk.AuthFactor{bound, superseded},
	}
	p = &qrdbUserAuthFactorServicerProxy{resolve: func() qrdbsdk.UserAuthFactorServicer { return complete }}
	got, err = p.ListStrict(qrdbsdk.ContextWithTenant(ctx, "tenant-a"), 42)
	if err != nil {
		t.Fatalf("ListStrict over a complete service: %v", err)
	}
	if len(got) != 2 || got[0] != bound || got[1] != superseded {
		t.Fatalf("ListStrict = %+v, want the bound and the superseded factor in order", got)
	}
	complete.requireOneCall(t, 42, "tenant-a")
}

// factorCallRecorder records the user and tenant a delegate was called for.
type factorCallRecorder struct {
	userIDs []uint64
	tenants []string
}

func (r *factorCallRecorder) record(ctx context.Context, userID uint64) {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	r.userIDs = append(r.userIDs, userID)
	r.tenants = append(r.tenants, tenant)
}

func (r *factorCallRecorder) requireOneCall(t *testing.T, userID uint64, tenant string) {
	t.Helper()
	if len(r.userIDs) != 1 || r.userIDs[0] != userID || r.tenants[0] != tenant {
		t.Fatalf("delegate calls = users %v tenants %q, want one call for user %d of %q", r.userIDs, r.tenants, userID, tenant)
	}
}

// completeStrictFactorServicer answers ListStrict with every factor while its
// List answers only the embedded recorder's one.
type completeStrictFactorServicer struct {
	*recordingUserAuthFactorServicer
	factorCallRecorder
	factors []*qrdbsdk.AuthFactor
}

func (s *completeStrictFactorServicer) ListStrict(ctx context.Context, userID uint64) ([]*qrdbsdk.AuthFactor, error) {
	s.record(ctx, userID)
	return s.factors, nil
}

// activeCheckFactorServicer answers the active-factor check with a fixed
// result.
type activeCheckFactorServicer struct {
	*recordingUserAuthFactorServicer
	factorCallRecorder
	active bool
	err    error
}

func (s *activeCheckFactorServicer) HasActiveFactor(ctx context.Context, userID uint64) (bool, error) {
	s.record(ctx, userID)
	return s.active, s.err
}

// TestQRDBUserAuthFactorServicerProxy_HasActiveFactor pins that the proxy
// forwards the delegate's own check and never answers from List.
func TestQRDBUserAuthFactorServicerProxy_HasActiveFactor(t *testing.T) {
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "tenant-a")
	errCheck := errors.New("injected active-factor check failure")
	for name, tc := range map[string]struct {
		active bool
		err    error
	}{
		"active":      {active: true},
		"none active": {},
		"check fails": {err: errCheck},
	} {
		t.Run(name, func(t *testing.T) {
			delegate := &activeCheckFactorServicer{
				recordingUserAuthFactorServicer: &recordingUserAuthFactorServicer{factor: &qrdbsdk.AuthFactor{ID: "f1", UserID: 42}},
				active:                          tc.active,
				err:                             tc.err,
			}
			p := &qrdbUserAuthFactorServicerProxy{resolve: func() qrdbsdk.UserAuthFactorServicer { return delegate }}
			active, err := p.HasActiveFactor(ctx, 42)
			if active != tc.active || !errors.Is(err, tc.err) {
				t.Fatalf("HasActiveFactor = (%v, %v), want (%v, %v)", active, err, tc.active, tc.err)
			}
			delegate.requireOneCall(t, 42, "tenant-a")
			if len(delegate.calls) != 0 {
				t.Fatalf("other delegate calls = %v, want none", delegate.calls)
			}
		})
	}

	t.Run("no check", func(t *testing.T) {
		lenient := &recordingUserAuthFactorServicer{factor: &qrdbsdk.AuthFactor{ID: "f1", UserID: 42}}
		p := &qrdbUserAuthFactorServicerProxy{resolve: func() qrdbsdk.UserAuthFactorServicer { return lenient }}
		if active, err := p.HasActiveFactor(ctx, 42); active || !errors.Is(err, iam.ErrActiveFactorCheckUnavailable) {
			t.Fatalf("HasActiveFactor over a service without the check = (%v, %v), want ErrActiveFactorCheckUnavailable", active, err)
		}
		if len(lenient.calls) != 0 {
			t.Fatalf("delegate calls = %v, want none", lenient.calls)
		}
	})
}

// errDivergentStrictList is the sentinel divergentStrictFactorServicer's
// ListStrict returns.
var errDivergentStrictList = errors.New("strict enumeration found an unreadable factor")

// divergentStrictFactorServicer is a delegate whose lenient List and strict
// ListStrict disagree: List answers a partial list with a nil error, and
// ListStrict fails with errDivergentStrictList.
type divergentStrictFactorServicer struct {
	*recordingUserAuthFactorServicer
	strictCalls int
}

func (d *divergentStrictFactorServicer) ListStrict(context.Context, uint64) ([]*qrdbsdk.AuthFactor, error) {
	d.strictCalls++
	return nil, errDivergentStrictList
}

// TestQRDBUserAuthFactorServicerProxy_ResolvesPerCall proves the auth-factor
// proxy delegates to the live servicer once it becomes available.
func TestQRDBUserAuthFactorServicerProxy_ResolvesPerCall(t *testing.T) {
	ctx := context.Background()

	var live *recordingUserAuthFactorServicer
	p := &qrdbUserAuthFactorServicerProxy{resolve: func() qrdbsdk.UserAuthFactorServicer {
		if live == nil {
			return nil
		}
		return live
	}}

	if err := p.Add(ctx, 1, &qrdbsdk.AuthFactor{}); err == nil {
		t.Fatal("expected failure while servicer is unavailable")
	}

	live = &recordingUserAuthFactorServicer{factor: &qrdbsdk.AuthFactor{ID: "f1", UserID: 42}}
	if err := p.Add(ctx, 42, &qrdbsdk.AuthFactor{Type: qrdbsdk.AuthFactorMTLS}); err != nil {
		t.Fatalf("post-unseal Add failed: %v", err)
	}
	factors, err := p.List(ctx, 42)
	if err != nil {
		t.Fatalf("post-unseal List failed: %v", err)
	}
	if len(factors) != 1 || factors[0].ID != "f1" {
		t.Fatalf("unexpected factors: %+v", factors)
	}
	if len(live.calls) != 2 || live.calls[0] != "Add" || live.calls[1] != "List" {
		t.Fatalf("expected [Add List] delegations, got %v", live.calls)
	}
}

// TestBuildQRDBRegisterOptions_AlwaysIncludesUserSurface proves the qrdb.v1
// gRPC registration always carries the user + user-auth-factor register
// options (via the lazy proxies) even when the credential / ceremony /
// barrier services are not wired — the exact Phase 8 transport-parity gap
// that left the SDK factor surface without a wire on gRPC and Unix.
func TestBuildQRDBRegisterOptions_AlwaysIncludesUserSurface(t *testing.T) {
	s := &Server{}

	opts := s.buildQRDBRegisterOptions()
	if want := 6 + len(s.qrdbRAGRegisterOptions()); len(opts) != want {
		t.Fatalf("expected exactly the %d always-on proxy options (barrier, user, user-auth-factor, backup, dek, timeseries, plus rag when compiled) on a bare server, got %d", want, len(opts))
	}
	for i, opt := range opts {
		if opt == nil {
			t.Fatalf("option %d is nil", i)
		}
	}
}

// TestQRDBUserServiceUnavailableError_Message pins the operator-facing
// message format.
func TestQRDBUserServiceUnavailableError_Message(t *testing.T) {
	err := &QRDBUserServiceUnavailableError{Surface: "user"}
	want := "qrdb user service unavailable (embedded node absent or sealed)"
	if err.Error() != want {
		t.Fatalf("expected %q, got %q", want, err.Error())
	}
}
