package qrdbadapter

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

func userEmails(users []*iam.User) []string {
	out := make([]string, len(users))
	for i, u := range users {
		out[i] = u.Email
	}
	return out
}

// A role filter is applied to the whole tenant before the offset/limit
// window, so the window counts matching users only.
func TestListUsers_RoleFilterAppliesBeforePagination(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	seedListUsers(svc, 300)
	want := make([]string, 10)
	for i := range want {
		want[i] = fmt.Sprintf("role-x-%02d@acme.test", i)
		svc.seed(&qrdbsdk.User{Username: want[i], Email: want[i], TenantID: testTenant, RoleIDs: []string{"role-x"}})
	}
	svc.seed(&qrdbsdk.User{Username: "other@x.test", Email: "other@x.test", TenantID: "other", RoleIDs: []string{"role-x"}})

	filter := map[string]interface{}{"role": "role-x"}
	users, err := store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: filter})
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if got := usernames(users); !slices.Equal(got, want) {
		t.Fatalf("role filter returned %d users %v, want %v", len(got), got, want)
	}

	users, err = store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: filter, Offset: 3, Limit: 4})
	if err != nil {
		t.Fatalf("ListUsers offset 3 limit 4: %v", err)
	}
	if got := usernames(users); !slices.Equal(got, want[3:7]) {
		t.Fatalf("offset 3 limit 4 returned %v, want %v", got, want[3:7])
	}

	users, err = store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: filter, Offset: 10, Limit: 4})
	if err != nil {
		t.Fatalf("ListUsers offset 10 limit 4: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("offset past the matches returned %v, want none", usernames(users))
	}
}

// An email filter returns the one tenant user with that email (compared
// after normalisation), and combines with a role filter.
func TestListUsers_EmailFilterReturnsTheMatchingUser(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()

	seedListUsers(svc, 5)
	svc.seed(&qrdbsdk.User{Username: "target", Email: "target@acme.test", TenantID: testTenant, RoleIDs: []string{"role-a"}})
	svc.seed(&qrdbsdk.User{Username: "target-other", Email: "target@acme.test", TenantID: "other", RoleIDs: []string{"role-a"}})

	cases := []struct {
		name   string
		filter map[string]interface{}
		want   []string
	}{
		{"email upper case", map[string]interface{}{"email": "TARGET@ACME.TEST"}, []string{"target@acme.test"}},
		{"email nobody has", map[string]interface{}{"email": "nobody@acme.test"}, []string{}},
		{"email with a role it lacks", map[string]interface{}{"email": "target@acme.test", "role": "role-b"}, []string{}},
		{"email with a role it holds", map[string]interface{}{"email": "target@acme.test", "role": "role-a"}, []string{"target@acme.test"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			users, err := store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: tc.filter})
			if err != nil {
				t.Fatalf("ListUsers: %v", err)
			}
			if got := userEmails(users); !slices.Equal(got, tc.want) {
				t.Fatalf("returned %v, want %v", got, tc.want)
			}
		})
	}
}

// A filter the storage cannot apply is refused as invalid input instead of
// being ignored (which would list the whole tenant).
func TestListUsers_UnsupportedFilterIsRefused(t *testing.T) {
	svc := newFakeUserServicer()
	store := newTestUserStorage(t, svc)
	ctx := context.Background()
	seedListUsers(svc, 3)
	// The refusal must not depend on reading the store.
	svc.forceErr = errors.New("store must not be read for an unsupported filter")

	cases := map[string]map[string]interface{}{
		"unknown key":        {"username": "user-0000@acme.test"},
		"non-string role":    {"role": 7},
		"non-string email":   {"email": []string{"a@acme.test"}},
		"known plus unknown": {"role": "role-x", "status": "active"},
	}
	for name, filter := range cases {
		t.Run(name, func(t *testing.T) {
			users, err := store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: filter})
			var qb *dberrors.QBError
			if !errors.As(err, &qb) || qb.Code != dberrors.ErrInvalidInput {
				t.Fatalf("ListUsers err = %v (users %d), want a QBError with code ErrInvalidInput", err, len(users))
			}
			if users != nil {
				t.Fatalf("refused listing returned users %v", usernames(users))
			}
		})
	}
}

// Against a real qrdb node, the role and email filters return only the
// matching users of the tenant, windowed after filtering.
func TestListUsers_FiltersOnNode(t *testing.T) {
	store := newNodeUserStorage(t)
	ctx := tenantContext(testTenant)
	role := "role-list-" + uniqueSubject()

	var withRole, without []string
	for i := 0; i < 5; i++ {
		u := newNodeUser(uniqueSubject())
		if i%2 == 0 && len(withRole) < 3 {
			u.Roles = []string{role}
			withRole = append(withRole, strings.ToLower(u.Email))
		} else {
			without = append(without, strings.ToLower(u.Email))
		}
		if err := store.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser %s: %v", u.Email, err)
		}
	}
	if len(withRole) != 3 || len(without) != 2 {
		t.Fatalf("seeding split %d/%d, want 3/2", len(withRole), len(without))
	}

	filter := map[string]interface{}{"role": role}
	users, err := store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: filter})
	if err != nil {
		t.Fatalf("ListUsers role: %v", err)
	}
	if got := userEmails(users); !slices.Equal(got, withRole) {
		t.Fatalf("role filter returned %v, want %v", got, withRole)
	}

	users, err = store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: filter, Offset: 1, Limit: 1})
	if err != nil {
		t.Fatalf("ListUsers role offset 1 limit 1: %v", err)
	}
	if got := userEmails(users); !slices.Equal(got, withRole[1:2]) {
		t.Fatalf("role filter offset 1 limit 1 returned %v, want %v", got, withRole[1:2])
	}

	users, err = store.ListUsers(ctx, testTenant, iam.ListOptions{Filter: map[string]interface{}{"email": without[1]}})
	if err != nil {
		t.Fatalf("ListUsers email: %v", err)
	}
	if got := userEmails(users); !slices.Equal(got, without[1:2]) {
		t.Fatalf("email filter returned %v, want %v", got, without[1:2])
	}
}

// Against a real qrdb node, one list with the largest limit returns every
// user of the tenant: the first-owner check decides on that one window, so a
// page size the store capped would hide an owner.
func TestListUsers_OneWindowHoldsTheWholeTenantOnNode(t *testing.T) {
	store := newNodeUserStorage(t)
	ctx := tenantContext(testTenant)
	const total = 130
	for i := range total {
		if err := store.CreateUser(ctx, newNodeUser(uniqueSubject())); err != nil {
			t.Fatalf("CreateUser %d: %v", i, err)
		}
	}
	users, err := store.ListUsers(ctx, testTenant, iam.ListOptions{Limit: math.MaxInt32})
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) < total {
		t.Fatalf("ListUsers returned %d users, want at least the %d created", len(users), total)
	}
}
