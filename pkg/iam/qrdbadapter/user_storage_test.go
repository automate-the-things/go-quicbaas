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

package qrdbadapter

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

const testTenant = "acme"

var errInjected = errors.New("injected store failure")

func newTestUser() *iam.User {
	return &iam.User{
		TenantID:    testTenant,
		Email:       "alice@acme.test",
		Username:    "alice",
		Name:        "Alice",
		Roles:       []string{"role-admin"},
		AuthMethods: []string{"webauthn"},
		Lifecycle:   iam.LifecycleActive,
		Attributes:  map[string]string{"dept": "eng"},
	}
}

// -----------------------------------------------------------------------------
// CreateUser
// -----------------------------------------------------------------------------

// TestCreateUser_StampsTheStoreAssignedIdentity is the heart of #359: the store
// mints the identity and the record carries it, so nothing has to correlate two
// identifier spaces afterwards.
func TestCreateUser_StampsTheStoreAssignedIdentity(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if u.ID == 0 {
		t.Fatal("CreateUser must stamp the store-assigned id onto the record")
	}
	stored, err := svc.GetUser(ctx, u.ID)
	if err != nil {
		t.Fatalf("the stamped id must address the record qrdb wrote: %v", err)
	}
	if stored.Email != "alice@acme.test" {
		t.Fatalf("Email = %q, want the canonical login key to reach the store", stored.Email)
	}
	if stored.Username != "alice" {
		t.Fatalf("Username = %q, want the account's handle", stored.Username)
	}
	if stored.Name != "Alice" {
		t.Fatalf("Name = %q, want the display name preserved separately", stored.Name)
	}
}

// TestCreateUser_SendsEmailOrDeclaresItsAbsence covers the runtime break a green
// build says nothing about: qrdb refuses a create that omits the login key
// unless the caller declares the omission.
func TestCreateUser_SendsEmailOrDeclaresItsAbsence(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	// A user with no email is legitimate — an mTLS- or PIV-only identity that
	// authenticates by certificate — and the adapter declares it rather than
	// letting the store refuse.
	u := &iam.User{
		TenantID: testTenant, Username: "node-daemon", Name: "Node Daemon", Lifecycle: iam.LifecycleActive,
		CertBindings: []qrdbsdk.CertBinding{{Thumbprint: "spki-node-daemon", Kind: qrdbsdk.CertBindingSPKIThumbprint}},
	}
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("a user with no email must be created with the omission declared: %v", err)
	}
	stored, err := svc.GetUser(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if stored.Email != "" {
		t.Fatalf("Email = %q, want empty", stored.Email)
	}
	if stored.Username != "node-daemon" {
		t.Fatalf("Username = %q, want the handle", stored.Username)
	}

	// Neither an email nor a certificate binding: nothing could log in as it,
	// so it is refused before qrdb is asked to write it.
	ghost := &iam.User{TenantID: testTenant, Username: "ghost", Name: "Ghost", Lifecycle: iam.LifecycleActive}
	var noKey *iam.PrincipalWithoutLoginKeyError
	if err := store.CreateUser(ctx, ghost); !errors.As(err, &noKey) {
		t.Fatalf("CreateUser err = %v, want PrincipalWithoutLoginKeyError", err)
	}
	if _, err := svc.GetUserByUsername(ctx, testTenant, "ghost"); err == nil {
		t.Fatal("a refused create reached the qrdb store")
	}
}

func TestCreateUser_DuplicateEmailMapsToAlreadyExists(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	if err := store.CreateUser(ctx, newTestUser()); err != nil {
		t.Fatalf("first CreateUser: %v", err)
	}
	err := store.CreateUser(ctx, newTestUser())
	if !errors.Is(err, iam.ErrAlreadyExists) {
		t.Fatalf("err = %v, want iam.ErrAlreadyExists for a duplicate login key", err)
	}
}

func TestCreateUser_CoreErrorIsWrapped(t *testing.T) {
	svc := newFakeUserServicer()
	svc.forceErr = errInjected
	store := newTestUserStorage(t, svc)
	if err := store.CreateUser(context.Background(), newTestUser()); !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want the store failure surfaced", err)
	}
}

// -----------------------------------------------------------------------------
// GetUser / GetUserByEmail / GetUserByUsername
// -----------------------------------------------------------------------------

// TestGetUser_DeletedTenantIsNotFound: once a tenant is deleted, qrdb refuses
// to route its id. Reading a user through it is answered not-found, not
// surfaced as an internal failure.
func TestGetUser_DeletedTenantIsNotFound(t *testing.T) {
	svc := newFakeUserServicer()
	svc.forceErr = &qrdbsdk.TenantDeletedError{TenantID: testTenant}
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	if _, err := store.GetUser(ctx, testTenant, 1001); !errors.Is(err, iam.ErrTenantNotFound) {
		t.Fatalf("GetUser err = %v, want iam.ErrTenantNotFound", err)
	}
	if _, err := store.GetUserByEmail(ctx, testTenant, "alice@acme.example"); !errors.Is(err, iam.ErrTenantNotFound) {
		t.Fatalf("GetUserByEmail err = %v, want iam.ErrTenantNotFound", err)
	}
}

func TestGetUser_RoundTripsEveryProjectedField(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	got, err := store.GetUser(ctx, testTenant, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if got.Email != u.Email || got.Name != u.Name || got.TenantID != u.TenantID {
		t.Fatalf("identity fields did not round trip: %+v", got)
	}
	if len(got.Roles) != 1 || got.Roles[0] != "role-admin" {
		t.Fatalf("Roles = %v", got.Roles)
	}
	if len(got.AuthMethods) != 1 || got.AuthMethods[0] != "webauthn" {
		t.Fatalf("AuthMethods = %v", got.AuthMethods)
	}
	if got.Lifecycle != iam.LifecycleActive {
		t.Fatalf("Lifecycle = %q, want active", got.Lifecycle)
	}
	if got.Attributes["dept"] != "eng" {
		t.Fatalf("Attributes = %v", got.Attributes)
	}
}

func TestGetUser_ZeroAndUnknownIDs(t *testing.T) {
	store := newTestUserStorage(t, newFakeUserServicer())
	ctx := context.Background()

	if _, err := store.GetUser(ctx, testTenant, 0); !errors.Is(err, iam.ErrInvalidUserID) {
		t.Fatalf("err = %v, want iam.ErrInvalidUserID for the zero id", err)
	}
	if _, err := store.GetUser(ctx, testTenant, 424242); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound for an id nothing is stored under", err)
	}
}

// TestGetUserByEmail_ResolvesThroughTheCanonicalIndex is the burn-in regression.
// The login ceremony resolves a verified factor by email; before this change the
// lookup went through a broker-owned side-index that a user created any other
// way was simply absent from, so the record existed and the login was refused.
func TestGetUserByEmail_ResolvesThroughTheCanonicalIndex(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	// Seeded straight into qrdb — never through this adapter, so no broker-side
	// index could have been written for it.
	svc.seed(&qrdbsdk.User{
		Username: "burnin-operator@example.com",
		Email:    "burnin-operator@example.com",
		Name:     "Burn-in Operator",
		TenantID: testTenant,
		RoleIDs:  []string{"role-operator"},
	})

	got, err := store.GetUserByEmail(ctx, testTenant, "burnin-operator@example.com")
	if err != nil {
		t.Fatalf("a record present in qrdb must resolve by its canonical email: %v", err)
	}
	if got.Email != "burnin-operator@example.com" {
		t.Fatalf("Email = %q", got.Email)
	}
	if len(got.Roles) != 1 || got.Roles[0] != "role-operator" {
		t.Fatalf("Roles = %v, want the record's own roles", got.Roles)
	}
}

func TestGetUserByEmail_IsTenantScoped(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	svc.seed(&qrdbsdk.User{Username: "shared@x.test", Email: "shared@x.test", TenantID: "other"})

	// The same address in a tenant the caller did not ask about must not answer.
	if _, err := store.GetUserByEmail(ctx, testTenant, "shared@x.test"); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want a foreign-tenant record to be invisible", err)
	}
	if _, err := store.GetUserByEmail(ctx, "other", "shared@x.test"); err != nil {
		t.Fatalf("the owning tenant must still resolve it: %v", err)
	}
}

func TestGetUserByEmail_NormalizesAndRejectsEmptyInput(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	svc.seed(&qrdbsdk.User{Username: "mixed@case.test", Email: "mixed@case.test", TenantID: testTenant})

	if _, err := store.GetUserByEmail(ctx, testTenant, "  Mixed@Case.TEST "); err != nil {
		t.Fatalf("the canonical normalization must be applied before lookup: %v", err)
	}
	if _, err := store.GetUserByEmail(ctx, testTenant, ""); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want an empty email refused", err)
	}
	if _, err := store.GetUserByEmail(ctx, "", "mixed@case.test"); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want a lookup with no tenant refused rather than answered globally", err)
	}
}

func TestGetUserByUsername_ResolvesAndFailsClosed(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	svc.seed(&qrdbsdk.User{Username: "admin", TenantID: testTenant, Name: "Bootstrap Admin"})

	got, err := store.GetUserByUsername(ctx, testTenant, "admin")
	if err != nil {
		t.Fatalf("GetUserByUsername: %v", err)
	}
	if got.Name != "Bootstrap Admin" {
		t.Fatalf("Name = %q", got.Name)
	}
	if _, err := store.GetUserByUsername(ctx, testTenant, "nobody"); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound", err)
	}
}

// -----------------------------------------------------------------------------
// UpdateUser
// -----------------------------------------------------------------------------

func TestUpdateUser_AppliesAFullReplacement(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	u.Name = "Alice Renamed"
	u.Roles = []string{"role-auditor"}
	if err := store.UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	got, err := store.GetUser(ctx, testTenant, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if got.Name != "Alice Renamed" {
		t.Fatalf("Name = %q", got.Name)
	}
	if len(got.Roles) != 1 || got.Roles[0] != "role-auditor" {
		t.Fatalf("Roles = %v", got.Roles)
	}
}

// TestUpdateUser_SendsLifecycleAsATransition pins that the state is handed to
// qrdb's transition table rather than written as a field, which is what makes an
// illegal move the store's decision instead of this adapter's.
func TestUpdateUser_SendsLifecycleAsATransition(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	u.Lifecycle = iam.LifecyclePending
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	u.Lifecycle = iam.LifecycleActive
	if err := store.UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if svc.lastUpdate == nil || svc.lastUpdate.Lifecycle != qrdbsdk.LifecycleActive {
		t.Fatalf("the update must carry the lifecycle transition, got %+v", svc.lastUpdate)
	}
	got, _ := store.GetUser(ctx, testTenant, u.ID)
	if !got.CanAuthenticate() {
		t.Fatal("an activated account must be able to authenticate")
	}
}

func TestUpdateUser_ZeroAndUnknownIDs(t *testing.T) {
	store := newTestUserStorage(t, newFakeUserServicer())
	ctx := context.Background()

	u := newTestUser()
	u.ID = 0
	if err := store.UpdateUser(ctx, u); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound for a record with no id", err)
	}
	u.ID = 999999
	if err := store.UpdateUser(ctx, u); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound for an id nothing is stored under", err)
	}
}

// -----------------------------------------------------------------------------
// DeleteUser
// -----------------------------------------------------------------------------

// TestMarkUserDeleting_SendsTheLifecycleAndNothingElse is the shape the store's
// terminal rule requires.
//
// A record that is already `deleting` refuses any update that would CHANGE it,
// permitting only a re-assertion of the state it holds. A marker that carried
// the rest of the user would therefore be rejected the SECOND time it ran — and
// the second time is a retried deletion, which is the case the terminal state
// exists to make resumable. Asserting the request shape is what stops a
// well-meaning "send the whole record" edit from reintroducing that.
func TestMarkUserDeleting_SendsTheLifecycleAndNothingElse(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := store.MarkUserDeleting(ctx, testTenant, u.ID); err != nil {
		t.Fatalf("MarkUserDeleting: %v", err)
	}
	req := svc.lastUpdate
	if req == nil || req.Lifecycle != qrdbsdk.LifecycleDeleting {
		t.Fatalf("the marker must carry the deleting transition, got %+v", req)
	}
	if !onlyReassertsLifecycle(req) {
		t.Fatalf("the marker must carry the lifecycle and nothing else, got %+v", req)
	}

	// And it is idempotent, which is what a retried deletion depends on.
	if err := store.MarkUserDeleting(ctx, testTenant, u.ID); err != nil {
		t.Fatalf("re-marking an already-marked record must be a no-op, got %v", err)
	}

	got, err := store.GetUser(ctx, testTenant, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if got.CanAuthenticate() {
		t.Fatal("a record claimed for deletion must not be able to authenticate")
	}
}

func TestMarkUserDeleting_ZeroAndUnknownIDs(t *testing.T) {
	store := newTestUserStorage(t, newFakeUserServicer())
	ctx := context.Background()

	if err := store.MarkUserDeleting(ctx, testTenant, 0); !errors.Is(err, iam.ErrInvalidUserID) {
		t.Fatalf("err = %v, want iam.ErrInvalidUserID", err)
	}
	if err := store.MarkUserDeleting(ctx, testTenant, 424242); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound", err)
	}
}

// TestDeleteUser_RemovesTheRecord. The deletion CLAIM is made by
// IdentityStore.DeleteUser before it sweeps credentials, and by qrdb's own
// DeleteUser as its first act; this layer does not add a third marker.
func TestDeleteUser_RemovesTheRecord(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := store.DeleteUser(ctx, testTenant, u.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := store.GetUser(ctx, testTenant, u.ID); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want the record gone", err)
	}
}

// TestDeleteUser_SurvivesAMarkedRecord: a deletion that was interrupted after
// the claim must still be completable. It is the reason the claim is a
// lifecycle-only request rather than a full-record write.
func TestDeleteUser_SurvivesAMarkedRecord(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := store.MarkUserDeleting(ctx, testTenant, u.ID); err != nil {
		t.Fatalf("MarkUserDeleting: %v", err)
	}
	if err := store.DeleteUser(ctx, testTenant, u.ID); err != nil {
		t.Fatalf("a deletion resumed after its claim must complete: %v", err)
	}
}

func TestDeleteUser_ZeroAndUnknownIDs(t *testing.T) {
	store := newTestUserStorage(t, newFakeUserServicer())
	ctx := context.Background()

	if err := store.DeleteUser(ctx, testTenant, 0); !errors.Is(err, iam.ErrInvalidUserID) {
		t.Fatalf("err = %v, want iam.ErrInvalidUserID", err)
	}
	if err := store.DeleteUser(ctx, testTenant, 424242); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound", err)
	}
}

// -----------------------------------------------------------------------------
// ListUsers
// -----------------------------------------------------------------------------

// TestListUsers_ReturnsEveryTenantRecord is a regression against the old
// listing, which silently skipped any user that had no correlation entry — so a
// user created outside this adapter was invisible to an operator listing them.
func TestListUsers_ReturnsEveryTenantRecord(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	if err := store.CreateUser(ctx, newTestUser()); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	svc.seed(&qrdbsdk.User{Username: "seeded@acme.test", Email: "seeded@acme.test", TenantID: testTenant})
	svc.seed(&qrdbsdk.User{Username: "elsewhere@x.test", Email: "elsewhere@x.test", TenantID: "other"})

	users, err := store.ListUsers(ctx, testTenant, iam.ListOptions{})
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("len(users) = %d, want both of the tenant's records", len(users))
	}
	for _, u := range users {
		if u.TenantID != testTenant {
			t.Fatalf("listing leaked a record from %q", u.TenantID)
		}
	}
}

func TestListUsers_CoreErrorIsSurfaced(t *testing.T) {
	svc := newFakeUserServicer()
	svc.forceErr = errInjected
	store := newTestUserStorage(t, svc)
	if _, err := store.ListUsers(context.Background(), testTenant, iam.ListOptions{}); !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want the store failure surfaced", err)
	}
}

// seedListUsers seeds n users into the tenant, named in listing order.
func seedListUsers(svc *fakeUserServicer, n int, roleIDs ...string) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("user-%04d@acme.test", i)
		svc.seed(&qrdbsdk.User{Username: names[i], Email: names[i], TenantID: testTenant, RoleIDs: roleIDs})
	}
	return names
}

func usernames(users []*iam.User) []string {
	out := make([]string, len(users))
	for i, u := range users {
		out[i] = u.Username
	}
	return out
}

// TestListUsers_HonoursExactOffsets is a regression against the old offset to
// page translation (offset/limit + 1), which answered an offset that is not a
// multiple of the limit with the page holding it rather than a window starting
// at it: offset 255 with limit 256 returned users 0..255 again.
func TestListUsers_HonoursExactOffsets(t *testing.T) {
	for _, tc := range []struct {
		name          string
		total         int
		offset, limit int
		from, to      int
	}{
		{name: "first page", total: 600, offset: 0, limit: 256, from: 0, to: 256},
		{name: "aligned offset", total: 600, offset: 256, limit: 256, from: 256, to: 512},
		{name: "unaligned offset", total: 600, offset: 255, limit: 256, from: 255, to: 511},
		{name: "unaligned offset reaching a short last page", total: 300, offset: 255, limit: 256, from: 255, to: 300},
		{name: "offset at the end", total: 600, offset: 600, limit: 256, from: 0, to: 0},
		{name: "unaligned offset past the end", total: 600, offset: 700, limit: 7, from: 0, to: 0},
		{name: "limit zero lists the store's default page", total: 150, offset: 40, limit: 0, from: 0, to: fakeDefaultPageSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newFakeUserServicer()
			names := seedListUsers(svc, tc.total)
			store := newTestUserStorage(t, svc)

			users, err := store.ListUsers(context.Background(), testTenant, iam.ListOptions{Offset: tc.offset, Limit: tc.limit})
			if err != nil {
				t.Fatalf("ListUsers: %v", err)
			}
			if got, want := usernames(users), names[tc.from:tc.to]; !slices.Equal(got, want) {
				t.Fatalf("ListUsers(offset %d, limit %d) returned %d users starting %v, want %d starting %v",
					tc.offset, tc.limit, len(got), got[:min(1, len(got))], len(want), want[:min(1, len(want))])
			}
		})
	}
}

// TestListUsers_SecondPageErrorIsSurfaced proves a failure reading the page
// after the one holding an unaligned offset is mapped and returned, not
// dropped in favour of a short window.
func TestListUsers_SecondPageErrorIsSurfaced(t *testing.T) {
	svc := &failingPageServicer{fakeUserServicer: newFakeUserServicer(), failPage: 2}
	seedListUsers(svc.fakeUserServicer, 30)
	store := newTestUserStorage(t, svc)

	if _, err := store.ListUsers(context.Background(), testTenant, iam.ListOptions{Offset: 5, Limit: 10}); !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want the second page's failure surfaced", err)
	}
}

// createTenantServicer records the tenant each create reached the service in.
type createTenantServicer struct {
	*fakeUserServicer
	bound []string
}

func (c *createTenantServicer) CreateUser(ctx context.Context, req *qrdbsdk.CreateUserRequest) (*qrdbsdk.User, error) {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	c.bound = append(c.bound, tenant)
	return c.fakeUserServicer.CreateUser(ctx, req)
}

// TestCreateUser_BindsTheRecordsTenant proves a create reaches the service in
// the tenant of the record it writes, whatever tenant the caller's context
// carries: go-qrdb refuses a create in any tenant but the bound one.
func TestCreateUser_BindsTheRecordsTenant(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"unbound":      context.Background(),
		"other tenant": qrdbsdk.ContextWithTenant(context.Background(), "globex"),
	} {
		t.Run(name, func(t *testing.T) {
			svc := &createTenantServicer{fakeUserServicer: newFakeUserServicer()}
			if err := newTestUserStorage(t, svc).CreateUser(ctx, newTestUser()); err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			if !slices.Equal(svc.bound, []string{testTenant}) {
				t.Fatalf("create reached the service in %q, want %q", svc.bound, testTenant)
			}
		})
	}
}

// failingPageServicer fails one page of ListUsers and serves every other call
// from the embedded fake.
type failingPageServicer struct {
	*fakeUserServicer
	failPage int
}

func (f *failingPageServicer) ListUsers(ctx context.Context, req *qrdbsdk.ListUsersRequest) (*qrdbsdk.ListUsersResponse, error) {
	if req.Page == f.failPage {
		return nil, errInjected
	}
	return f.fakeUserServicer.ListUsers(ctx, req)
}

// TestDeleteRole_StripsEveryHolderOverQRDBAdapter is the regression for the
// cascade looping forever over this adapter: DeleteRole re-reads the last user
// of each page as an anchor at an unaligned offset, which the old page
// translation answered with the previous page, so the anchor never matched and
// the scan restarted until cancelled. The holders span more than two cascade
// pages (deleteRoleCascadePage is 256), and the deadline turns a loop into a
// failure rather than a hung test.
func TestDeleteRole_StripsEveryHolderOverQRDBAdapter(t *testing.T) {
	const (
		holders = 600
		roleID  = "role-cascade"
		keepID  = "role-keep"
	)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc := newFakeUserServicer()
	seedListUsers(svc, holders, keepID, roleID)
	users := newTestUserStorage(t, svc)
	roles := iam.NewMemoryStorage()
	if err := roles.CreateRole(ctx, &iam.Role{ID: roleID, TenantID: testTenant, Name: "cascade"}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: users, RoleStorage: roles})

	if err := store.DeleteRole(ctx, testTenant, roleID); err != nil {
		t.Fatalf("DeleteRole: %v", err)
	}

	for _, u := range svc.users {
		if slices.Contains(u.RoleIDs, roleID) {
			t.Fatalf("user %s still holds the deleted role", u.Username)
		}
		if !slices.Contains(u.RoleIDs, keepID) {
			t.Fatalf("user %s lost a role the cascade must leave alone", u.Username)
		}
	}
	if _, err := roles.GetRole(ctx, testTenant, roleID); !errors.Is(err, iam.ErrRoleNotFound) {
		t.Fatalf("GetRole after DeleteRole: err = %v, want iam.ErrRoleNotFound", err)
	}
}

// lockedUserServicer serialises calls into the fake servicer, which keeps its
// records in a plain map and is not safe to call from several goroutines.
type lockedUserServicer struct {
	mu  sync.Mutex
	svc *fakeUserServicer
}

func (l *lockedUserServicer) CreateUser(ctx context.Context, req *qrdbsdk.CreateUserRequest) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.CreateUser(ctx, req)
}

func (l *lockedUserServicer) GetUser(ctx context.Context, id uint64) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.GetUser(ctx, id)
}

func (l *lockedUserServicer) GetUserByUsername(ctx context.Context, tenantID, username string) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.GetUserByUsername(ctx, tenantID, username)
}

func (l *lockedUserServicer) GetUserByEmail(ctx context.Context, tenantID, email string) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.GetUserByEmail(ctx, tenantID, email)
}

func (l *lockedUserServicer) UserByCertThumbprint(ctx context.Context, thumbprint string) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.UserByCertThumbprint(ctx, thumbprint)
}

func (l *lockedUserServicer) RemoveCertBinding(ctx context.Context, userID uint64, thumbprint string) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.RemoveCertBinding(ctx, userID, thumbprint)
}

func (l *lockedUserServicer) AddCertBinding(ctx context.Context, userID uint64, thumbprint string, at int64) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.AddCertBinding(ctx, userID, thumbprint, at)
}

func (l *lockedUserServicer) UpdateUser(ctx context.Context, req *qrdbsdk.UpdateUserRequest) (*qrdbsdk.User, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.UpdateUser(ctx, req)
}

func (l *lockedUserServicer) DeleteUser(ctx context.Context, id uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.DeleteUser(ctx, id)
}

func (l *lockedUserServicer) ListUsers(ctx context.Context, req *qrdbsdk.ListUsersRequest) (*qrdbsdk.ListUsersResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.ListUsers(ctx, req)
}

func (l *lockedUserServicer) EnableUser(ctx context.Context, id uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.EnableUser(ctx, id)
}

func (l *lockedUserServicer) DisableUser(ctx context.Context, id uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.DisableUser(ctx, id)
}

func (l *lockedUserServicer) SuspendUser(ctx context.Context, id uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.SuspendUser(ctx, id)
}

func (l *lockedUserServicer) UnsuspendUser(ctx context.Context, id uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc.UnsuspendUser(ctx, id)
}

var _ qrdbsdk.UserServicer = (*lockedUserServicer)(nil)

// A swap whose expected list is stale writes nothing; one whose list matches
// writes the new list.
func TestSwapUserRoles_OnlyWritesOverTheListThatWasRead(t *testing.T) {
	ctx := context.Background()
	svc := newFakeUserServicer()
	u := svc.seed(&qrdbsdk.User{Username: "swap", Email: "swap@example.com", TenantID: testTenant, RoleIDs: []string{"role-a"}})
	users := newTestUserStorage(t, svc)

	swapped, err := users.SwapUserRoles(ctx, testTenant, u.ID, []string{"role-b"}, []string{"role-c"})
	if err != nil || swapped {
		t.Fatalf("stale swap = (%v, %v), want (false, nil)", swapped, err)
	}
	if got := svc.users[u.ID].RoleIDs; !slices.Equal(got, []string{"role-a"}) {
		t.Fatalf("roles after stale swap = %v, want [role-a]", got)
	}

	swapped, err = users.SwapUserRoles(ctx, testTenant, u.ID, []string{"role-a"}, []string{"role-a", "role-b"})
	if err != nil || !swapped {
		t.Fatalf("matching swap = (%v, %v), want (true, nil)", swapped, err)
	}
	if got := svc.users[u.ID].RoleIDs; !slices.Equal(got, []string{"role-a", "role-b"}) {
		t.Fatalf("roles after swap = %v, want [role-a role-b]", got)
	}
}

// Many concurrent revoke-A / assign-B pairs over the qrdb adapter, each side
// on its own adapter instance in this process: every user ends without A and
// with B.
func TestConcurrentRoleRevokeAndAssign_QRDBAdapter(t *testing.T) {
	const (
		rounds = 200
		roleA  = "role-race-a"
		roleB  = "role-race-b"
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fake := newFakeUserServicer()
	svc := &lockedUserServicer{svc: fake}
	roles := iam.NewMemoryStorage()
	for _, id := range []string{roleA, roleB} {
		if err := roles.CreateRole(ctx, &iam.Role{ID: id, TenantID: testTenant, Name: id}); err != nil {
			t.Fatalf("CreateRole %s: %v", id, err)
		}
	}
	revoker := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: newTestUserStorage(t, svc), RoleStorage: roles})
	assigner := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: newTestUserStorage(t, svc), RoleStorage: roles})

	for i := range rounds {
		svc.mu.Lock()
		u := fake.seed(&qrdbsdk.User{
			Username: fmt.Sprintf("race%d", i),
			Email:    fmt.Sprintf("race%d@example.com", i),
			TenantID: testTenant,
			RoleIDs:  []string{roleA},
		})
		svc.mu.Unlock()

		var wg sync.WaitGroup
		var revokeErr, assignErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			revokeErr = revoker.RevokeRole(ctx, testTenant, u.ID, roleA)
		}()
		go func() {
			defer wg.Done()
			<-start
			assignErr = assigner.AssignRole(ctx, testTenant, u.ID, roleB)
		}()
		close(start)
		wg.Wait()
		if revokeErr != nil || assignErr != nil {
			t.Fatalf("round %d: revoke err = %v, assign err = %v", i, revokeErr, assignErr)
		}

		svc.mu.Lock()
		got := slices.Clone(fake.users[u.ID].RoleIDs)
		svc.mu.Unlock()
		if slices.Contains(got, roleA) || !slices.Contains(got, roleB) {
			t.Fatalf("round %d: roles = %v, want %s revoked and %s assigned", i, got, roleA, roleB)
		}
	}
}

// -----------------------------------------------------------------------------
// PIV resolution
// -----------------------------------------------------------------------------

func TestGetUserByPIVThumbprint_SPKIResolvesFirst(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	const spki = "AAAABBBBCCCCDDDDEEEEFFFFGGGGHHHHIIIIJJJJKKK"
	svc.seed(&qrdbsdk.User{
		Username: "piv@acme.test", Email: "piv@acme.test", TenantID: testTenant,
		CertBindings: []qrdbsdk.CertBinding{{Thumbprint: spki, Kind: qrdbsdk.CertBindingPIVAttested}},
	})

	got, err := store.GetUserByPIVThumbprint(ctx, spki)
	if err != nil {
		t.Fatalf("GetUserByPIVThumbprint: %v", err)
	}
	if got.Email != "piv@acme.test" {
		t.Fatalf("Email = %q", got.Email)
	}
}

func TestGetUserByPIVThumbprint_UnknownFailsClosed(t *testing.T) {
	store := newTestUserStorage(t, newFakeUserServicer())
	if _, err := store.GetUserByPIVThumbprint(context.Background(), "nothing-bound-here"); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound", err)
	}
}

// A racing update used to be able to leave a broker-side index entry naming
// the user for a binding the record no longer carries: the losing writer
// published last. The record is now the only authority, so a thumbprint it does
// not carry resolves nobody and there is no second lookup to fall through to.
func TestGetUserByPIVThumbprint_ResolvesOnlyWhatTheRecordCarries(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), testTenant)

	const (
		loser  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		winner = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	)
	u := newTestUser()
	u.SetPIVThumbprints(winner)
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if _, err := store.GetUserByPIVThumbprint(ctx, loser); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want a binding the record does not carry to resolve nobody", err)
	}
	if got, err := store.GetUserByPIVThumbprint(ctx, winner); err != nil || got.ID != u.ID {
		t.Fatalf("winner resolved (%v, %v), want %d", got, err, u.ID)
	}
}

func TestGetUserByPIVThumbprint_StoreFailureIsSurfacedNotReadAsAMiss(t *testing.T) {
	svc := newFakeUserServicer()
	svc.forceErr = errInjected
	store := newTestUserStorage(t, svc)

	_, err := store.GetUserByPIVThumbprint(context.Background(), "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want the store failure surfaced", err)
	}
	if errors.Is(err, iam.ErrUserNotFound) {
		t.Fatal("a store failure must not be reported as an unknown thumbprint")
	}
}

func TestGetUserByPIVThumbprint_EmptyThumbprintFailsClosed(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	svc.seed(&qrdbsdk.User{
		Username: "piv@acme.test", Email: "piv@acme.test", TenantID: testTenant,
		CertBindings: []qrdbsdk.CertBinding{{Thumbprint: "", Kind: qrdbsdk.CertBindingPIVAttested}},
	})

	if _, err := store.GetUserByPIVThumbprint(context.Background(), ""); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want iam.ErrUserNotFound", err)
	}
}

func TestUpdateUser_StoreFailureIsSurfaced(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	svc.forceErr = errInjected
	u.SetPIVThumbprints("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err := store.UpdateUser(ctx, u); !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want the store failure surfaced", err)
	}
}

// -----------------------------------------------------------------------------
// Fail-closed wiring
// -----------------------------------------------------------------------------

func TestQRDBUserStorage_FailsClosedWithoutAServicer(t *testing.T) {
	ctx := context.Background()

	nilResolver := NewQRDBUserStorage(nil)
	if _, err := nilResolver.GetUser(ctx, testTenant, 1001); err == nil {
		t.Fatal("a storage with no resolver must fail closed rather than panic")
	}

	nilServicer := NewQRDBUserStorage(&fakeResolver{svc: nil})
	if _, err := nilServicer.GetUser(ctx, testTenant, 1001); err == nil {
		t.Fatal("a resolver that yields no servicer must fail closed")
	}

	errResolver := NewQRDBUserStorage(&fakeResolver{err: errInjected})
	if _, err := errResolver.GetUser(ctx, testTenant, 1001); !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want the resolver failure surfaced", err)
	}
}

// -----------------------------------------------------------------------------
// Error mapping
// -----------------------------------------------------------------------------

func TestMapQRDBUserError(t *testing.T) {
	if got := mapQRDBUserError("op", nil); got != nil {
		t.Fatalf("a nil error must map to nil, got %v", got)
	}
	if got := mapQRDBUserError("get", &qrdbsdk.UserNotFoundError{ID: 7}); !errors.Is(got, iam.ErrUserNotFound) {
		t.Fatalf("got = %v, want iam.ErrUserNotFound", got)
	}
	if got := mapQRDBUserError("create", &qrdbsdk.UsernameExistsError{Username: "a"}); !errors.Is(got, iam.ErrAlreadyExists) {
		t.Fatalf("got = %v, want iam.ErrAlreadyExists", got)
	}
	// A deleted tenant holds no users: the lookup is answered not-found, never
	// reported as an internal failure.
	if got := mapQRDBUserError("get", &qrdbsdk.TenantDeletedError{TenantID: testTenant}); !errors.Is(got, iam.ErrTenantNotFound) {
		t.Fatalf("got = %v, want iam.ErrTenantNotFound for a deleted tenant", got)
	}
	// An error the mapper does not recognise is wrapped, never swallowed.
	got := mapQRDBUserError("update", errInjected)
	if !errors.Is(got, errInjected) {
		t.Fatalf("got = %v, want the original error preserved", got)
	}
}

// TestLivenessOutageThroughAdapter pins the production error shape: a store
// outage the user adapter wraps as an internal error is still classified as
// a retryable store outage by the token liveness check, while an unrecognised
// failure stays a refusal.
func TestLivenessOutageThroughAdapter(t *testing.T) {
	for _, code := range []qrdbsdk.ErrorCode{
		qrdbsdk.ErrUnavailable,
		qrdbsdk.ErrLeaderNotAvailable,
		qrdbsdk.ErrClusterNotReady,
		qrdbsdk.ErrTimeout,
		qrdbsdk.ErrDeadlineExceeded,
	} {
		err := mapQRDBUserError("get", &qrdbsdk.QRDBError{Code: code})
		if !platformtoken.IsStoreUnavailable(&platformtoken.LivenessCheckError{Cause: err}) {
			t.Errorf("code %v through the adapter: IsStoreUnavailable = false, want true (err %v)", code, err)
		}
	}
	err := mapQRDBUserError("get", errInjected)
	if platformtoken.IsStoreUnavailable(&platformtoken.LivenessCheckError{Cause: err}) {
		t.Errorf("unrecognised failure through the adapter: IsStoreUnavailable = true, want false (err %v)", err)
	}
}

func TestLastAuthIsAHighWaterMark(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	later := time.Now().UTC()
	earlier := later.Add(-time.Hour)

	u.LastAuth = &later
	if err := store.UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	// A delayed login reporting an older time must not roll the account back.
	u.LastAuth = &earlier
	if err := store.UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	got, err := store.GetUser(ctx, testTenant, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if got.LastAuth == nil || !got.LastAuth.Equal(later) {
		t.Fatalf("LastAuth = %v, want the high-water mark %v", got.LastAuth, later)
	}
}

// TestCreateUser_HonoursTheRequestedLifecycle guards the self-registration
// finding: a caller that names the state must get it, because the surface that
// creates an already-verified account then hands it a session immediately. A
// record persisted as pending holding an active bearer is the two disagreeing.
func TestCreateUser_HonoursTheRequestedLifecycle(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	u.Lifecycle = iam.LifecycleActive
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	got, err := store.GetUser(ctx, testTenant, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if got.Lifecycle != iam.LifecycleActive {
		t.Fatalf("Lifecycle = %q, want the requested active", got.Lifecycle)
	}
	if !got.CanAuthenticate() {
		t.Fatal("a user created active must be able to authenticate")
	}
}

// TestCoreUsername_MatchesTheStoresUsernameIndex pins that what the projection
// WRITES as the qrdb username is the same thing GetUserByUsername resolves. If
// these drift, a role assignment by username silently stops finding users.
func TestCoreUsername_MatchesTheStoresUsernameIndex(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	got, err := store.GetUserByUsername(ctx, testTenant, CoreUsername(u))
	if err != nil {
		t.Fatalf("the name the projection wrote must be the name the index resolves: %v", err)
	}
	if got.ID != u.ID {
		t.Fatalf("ID = %d, want %d", got.ID, u.ID)
	}
}

// TestCreateUser_ConcurrentDuplicateEmailIsAConflictNotAnInternalError.
//
// IdentityStore checks the email before creating, but the STORE is the one that
// enforces uniqueness: two concurrent creates both pass that check, qrdb accepts
// one and refuses the other. The loser must surface as the ordinary conflict
// every transport already maps, not as a server failure.
func TestCreateUser_ConcurrentDuplicateEmailIsAConflictNotAnInternalError(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	// The winner is already in the store, and carries a DIFFERENT username so
	// the collision can only be on the email.
	svc.seed(&qrdbsdk.User{
		Username: "someone-else", Email: "alice@acme.test", TenantID: testTenant,
	})

	err := store.CreateUser(ctx, newTestUser())
	if !errors.Is(err, iam.ErrEmailAlreadyExists) {
		t.Fatalf("err = %v, want iam.ErrEmailAlreadyExists", err)
	}
}

// TestCreateUser_DuplicateUsernameIsAConflict proves that a second user with
// a username the tenant already holds is refused as the username conflict,
// not as the email conflict and not as an internal error, and that the store
// keeps one user with that username. errors.Is on a QBError compares only the
// code, so the returned value is compared with each sentinel directly.
func TestCreateUser_DuplicateUsernameIsAConflict(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	if err := store.CreateUser(ctx, newTestUser()); err != nil {
		t.Fatalf("first CreateUser: %v", err)
	}
	second := newTestUser()
	second.Email = "alice-two@acme.test"

	err := store.CreateUser(ctx, second)
	var qbErr *dberrors.QBError
	if !errors.As(err, &qbErr) || qbErr.Code != dberrors.ErrAlreadyExists {
		t.Fatalf("err = %v, want a QBError with ErrAlreadyExists", err)
	}
	if err != iam.ErrAlreadyExists {
		t.Fatalf("err = %v, want iam.ErrAlreadyExists", err)
	}
	if err == iam.ErrEmailAlreadyExists {
		t.Fatalf("err = %v, a username conflict reported as the email conflict", err)
	}

	holders := 0
	for _, u := range svc.users {
		if u.TenantID == testTenant && u.Username == "alice" {
			holders++
		}
	}
	if holders != 1 {
		t.Fatalf("users with username alice = %d, want 1", holders)
	}
}

// failAfterCreateServicer commits the create and then fails the follow-up, which
// is the window in which a record exists that the caller was told did not.
type failAfterCreateServicer struct {
	*fakeUserServicer
	failUpdate error
	failDelete error
}

func (f *failAfterCreateServicer) DeleteUser(ctx context.Context, id uint64) error {
	if f.failDelete != nil {
		return f.failDelete
	}
	return f.fakeUserServicer.DeleteUser(ctx, id)
}

func (f *failAfterCreateServicer) UpdateUser(ctx context.Context, req *qrdbsdk.UpdateUserRequest) (*qrdbsdk.User, error) {
	if f.failUpdate != nil {
		return nil, f.failUpdate
	}
	return f.fakeUserServicer.UpdateUser(ctx, req)
}

// TestCreateUser_CompensatesAFailedFollowUp.
//
// qrdb has already committed the canonical record by the time the follow-up
// runs. Returning an error without undoing it leaves a half-initialised account
// the caller was told did not exist — and a retry then collides with its own
// email and username, so the caller can neither use it nor recreate it.
func TestCreateUser_CompensatesAFailedFollowUp(t *testing.T) {
	fake := newFakeUserServicer()
	svc := &failAfterCreateServicer{fakeUserServicer: fake, failUpdate: errInjected}
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser() // carries Attributes, so the follow-up update runs
	err := store.CreateUser(ctx, u)
	if !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want the follow-up failure surfaced", err)
	}
	if u.ID != 0 {
		t.Errorf("ID = %d, want it cleared: the create did not stand", u.ID)
	}
	if len(fake.users) != 0 {
		t.Fatalf("a failed create left %d record(s) behind", len(fake.users))
	}

	// And the proof that matters: the same create can be retried.
	svc.failUpdate = nil
	if err := store.CreateUser(ctx, newTestUser()); err != nil {
		t.Fatalf("a retry after a compensated create must succeed, got %v", err)
	}
}

// TestCreateUser_FailedCompensationIsReplayUnsafe proves a create whose
// compensating delete fails reports it as an *iam.UserRollbackError naming
// the surviving user, so the failure is terminal and not replayed.
func TestCreateUser_FailedCompensationIsReplayUnsafe(t *testing.T) {
	deleteErr := errors.New("delete met a leader election")
	fake := newFakeUserServicer()
	svc := &failAfterCreateServicer{fakeUserServicer: fake, failUpdate: errInjected, failDelete: deleteErr}
	store := newTestUserStorage(t, svc)

	err := store.CreateUser(context.Background(), newTestUser())
	var rollbackErr *iam.UserRollbackError
	if !errors.As(err, &rollbackErr) {
		t.Fatalf("err = %v, want an *iam.UserRollbackError", err)
	}
	if rollbackErr.UserID == 0 {
		t.Error("UserRollbackError.UserID = 0, want the surviving user's id")
	}
	if !errors.Is(err, errInjected) {
		t.Errorf("err = %v, want the follow-up failure as its cause", err)
	}
	if !errors.Is(rollbackErr.Rollback, deleteErr) {
		t.Errorf("Rollback = %v, want the delete failure", rollbackErr.Rollback)
	}
	if !iam.IsReplayUnsafe(err) {
		t.Errorf("err = %v is not replay-unsafe", err)
	}
}

// TestCreateUser_FailedCompensationKeepsPublicReason pins that a create whose
// compensation failed reads as the failure the caller asked about, while the
// deletion failure is carried as operator detail only.
func TestCreateUser_FailedCompensationKeepsPublicReason(t *testing.T) {
	deleteErr := errors.New("delete refused by peer node-b")
	fake := newFakeUserServicer()
	svc := &failAfterCreateServicer{fakeUserServicer: fake, failUpdate: errInjected, failDelete: deleteErr}
	store := newTestUserStorage(t, svc)

	err := store.CreateUser(context.Background(), newTestUser())
	var rollbackErr *iam.UserRollbackError
	if !errors.As(err, &rollbackErr) {
		t.Fatalf("err = %v, want an *iam.UserRollbackError", err)
	}
	// The cause is the follow-up failure under its operation prefix; the
	// public text is exactly that, with nothing of the deletion failure.
	if err.Error() != rollbackErr.Cause.Error() || !strings.Contains(err.Error(), errInjected.Error()) {
		t.Errorf("err = %q, want exactly the follow-up failure %q", err.Error(), rollbackErr.Cause.Error())
	}
	if strings.Contains(err.Error(), deleteErr.Error()) {
		t.Errorf("err = %q discloses the deletion failure", err.Error())
	}
	if detail := rollbackErr.OperatorDetail(); !strings.Contains(detail, deleteErr.Error()) {
		t.Errorf("OperatorDetail = %q, want it to contain %q", detail, deleteErr.Error())
	}
}

// A revoked certificate must stop resolving the user the moment the binding
// leaves the record.
func TestUpdateUser_RevokedThumbprintResolvesNobody(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	const legacy = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	u := newTestUser()
	u.SetPIVThumbprints(legacy)
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := store.GetUserByPIVThumbprint(ctx, legacy); err != nil {
		t.Fatalf("the binding must resolve before it is revoked: %v", err)
	}

	// Revoke it.
	u.CertBindings = nil
	if err := store.UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if _, err := store.GetUserByPIVThumbprint(ctx, legacy); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want the revoked thumbprint to resolve nobody", err)
	}
}

// A deleted user's certificate must resolve nobody.
func TestDeleteUser_DeletedUsersThumbprintResolvesNobody(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	const legacy = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	u := newTestUser()
	u.SetPIVThumbprints(legacy)
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := store.DeleteUser(ctx, testTenant, u.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := store.GetUserByPIVThumbprint(ctx, legacy); !errors.Is(err, iam.ErrUserNotFound) {
		t.Fatalf("err = %v, want the thumbprint gone with its user", err)
	}
}

// TestUpdateUser_AnEmptyAuthMethodSetClearsTheRestriction.
//
// The model defines an empty AuthMethods as "no restriction", so clearing one
// has to be expressible. It was not: every transport dropped the field on
// LENGTH rather than presence, so an account restricted to ["piv"] accepted the
// clear, answered success, and stayed restricted.
func TestUpdateUser_AnEmptyAuthMethodSetClearsTheRestriction(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	u := newTestUser()
	u.AuthMethods = []string{"piv"}
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	got, err := store.GetUser(ctx, testTenant, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if len(got.AuthMethods) != 1 || got.AuthMethods[0] != "piv" {
		t.Fatalf("AuthMethods = %v, want the restriction applied", got.AuthMethods)
	}

	// An explicitly EMPTY set — not a nil one — must reach the store as a clear.
	u.AuthMethods = []string{}
	if err := store.UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	got, err = store.GetUser(ctx, testTenant, u.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if len(got.AuthMethods) != 0 {
		t.Fatalf("AuthMethods = %v, want the restriction cleared", got.AuthMethods)
	}
}
