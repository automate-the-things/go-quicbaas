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

package webauthnstores

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

func isUserNotFound(err error) bool {
	var nf *qrdbtransport.UserNotFoundError
	return errors.As(err, &nf) && err.Error() != ""
}

func TestUserClient_LookupsAreTenantScoped(t *testing.T) {
	ctx := context.Background()
	c := NewUserClient()

	a, err := c.CreateUser(ctx, &qrdbtransport.CreateUserRequest{Username: "alice", Email: "Alice@Example.com", Name: "Alice", TenantID: "t1"})
	if err != nil || a.ID != 1 || a.Lifecycle != string(qrdbsdk.LifecycleActive) {
		t.Fatalf("CreateUser = %+v, %v", a, err)
	}
	c.Seed(10, "t2", "bob@example.com", "Bob")
	next, _ := c.CreateUser(ctx, &qrdbtransport.CreateUserRequest{Username: "carol", TenantID: "t2"})
	if next.ID != 11 {
		t.Fatalf("CreateUser after Seed(10) got id %d, want 11", next.ID)
	}

	if u, err := c.GetUserByUsername(ctx, "t1", "alice"); err != nil || u.ID != 1 {
		t.Fatalf("GetUserByUsername(t1, alice) = %+v, %v", u, err)
	}
	if _, err := c.GetUserByUsername(ctx, "t2", "alice"); !isUserNotFound(err) {
		t.Fatalf("another tenant found alice: %v", err)
	}
	if u, err := c.GetUserByEmail(ctx, "t1", "alice@example.COM"); err != nil || u.ID != 1 {
		t.Fatalf("GetUserByEmail is not case-insensitive: %+v, %v", u, err)
	}
	if u, err := c.GetUserByEmail(ctx, "", "bob@example.com"); err != nil || u.ID != 10 {
		t.Fatalf("GetUserByEmail across tenants = %+v, %v", u, err)
	}
	if _, err := c.GetUserByCertThumbprint(ctx, "thumb"); !isUserNotFound(err) {
		t.Fatalf("GetUserByCertThumbprint = %v", err)
	}

	got, _ := c.GetUser(ctx, 1)
	got.Email = "mutated"
	if again, _ := c.GetUser(ctx, 1); again.Email != "Alice@Example.com" {
		t.Fatal("GetUser returned the stored record, not a copy")
	}
	if _, err := c.GetUser(ctx, 99); !isUserNotFound(err) {
		t.Fatalf("GetUser(99) = %v", err)
	}

	all, _ := c.ListUsers(ctx, &qrdbtransport.ListUsersRequest{})
	if all.Total != 3 || all.Users[0].ID != 1 || all.Users[2].ID != 11 {
		t.Fatalf("ListUsers() = %+v", all.Users)
	}
	t2, _ := c.ListUsers(ctx, &qrdbtransport.ListUsersRequest{TenantID: "t2"})
	if t2.Total != 2 {
		t.Fatalf("ListUsers(t2) returned %d users, want 2", t2.Total)
	}
}

func TestUserClient_UpdateDeleteAndLifecycle(t *testing.T) {
	ctx := context.Background()
	c := NewUserClient()
	c.Seed(1, "t1", "a@example.com", "A")

	if _, err := c.UpdateUser(ctx, &qrdbtransport.UpdateUserRequest{ID: 2, Name: "x"}); !isUserNotFound(err) {
		t.Fatalf("UpdateUser of a missing user = %v", err)
	}
	u, err := c.UpdateUser(ctx, &qrdbtransport.UpdateUserRequest{ID: 1, Username: "a2", Name: "A2"})
	if err != nil || u.Username != "a2" || u.Name != "A2" || u.Email != "a@example.com" {
		t.Fatalf("UpdateUser = %+v, %v", u, err)
	}

	steps := []struct {
		op   func(context.Context, uint64) error
		want qrdbsdk.Lifecycle
	}{
		{c.DisableUser, qrdbsdk.LifecycleDisabled},
		{c.EnableUser, qrdbsdk.LifecycleActive},
		{c.SuspendUser, qrdbsdk.LifecycleSuspended},
		{c.UnsuspendUser, qrdbsdk.LifecycleActive},
	}
	for _, step := range steps {
		if err := step.op(ctx, 1); err != nil {
			t.Fatalf("lifecycle step to %s: %v", step.want, err)
		}
		if got, _ := c.GetUser(ctx, 1); got.Lifecycle != string(step.want) {
			t.Fatalf("lifecycle = %s, want %s", got.Lifecycle, step.want)
		}
		if err := step.op(ctx, 42); !isUserNotFound(err) {
			t.Fatalf("lifecycle step on a missing user = %v", err)
		}
	}

	_ = c.SuspendUser(ctx, 1)
	if u, err := c.ActivatePending(ctx, 1); err != nil || u.Lifecycle != string(qrdbsdk.LifecycleActive) {
		t.Fatalf("ActivatePending = %+v, %v", u, err)
	}
	if _, err := c.ActivatePending(ctx, 42); !isUserNotFound(err) {
		t.Fatalf("ActivatePending of a missing user = %v", err)
	}

	if err := c.DeleteUser(ctx, 1); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := c.GetUser(ctx, 1); !isUserNotFound(err) {
		t.Fatalf("GetUser after DeleteUser = %v", err)
	}
}

func TestUserClient_UnsupportedVerbsAreNamed(t *testing.T) {
	ctx := context.Background()
	c := NewUserClient()

	errs := map[string]error{}
	_, errs["AddCertBinding"] = c.AddCertBinding(ctx, 1, "thumb", 0)
	_, errs["RemoveCertBinding"] = c.RemoveCertBinding(ctx, 1, "thumb")
	_, errs["ActivateWithCertBinding"] = c.ActivateWithCertBinding(ctx, 1, "thumb", 0)
	for op, err := range errs {
		var unsupported *UnsupportedError
		if !errors.As(err, &unsupported) || unsupported.Op != op {
			t.Errorf("%s = %v, want UnsupportedError{Op: %q}", op, err, op)
			continue
		}
		if want := "webauthnstores.UserClient: unsupported operation: " + op; err.Error() != want {
			t.Errorf("%s message = %q, want %q", op, err.Error(), want)
		}
	}
}
