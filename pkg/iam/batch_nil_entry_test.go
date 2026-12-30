package iam

import (
	"context"
	"errors"
	"testing"
)

func assertNilEntryRefused(t *testing.T, err error, field string) {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("error = %v; want a validation error naming %s", err, field)
	}
	if ve.Field != field {
		t.Fatalf("validation field = %q; want %q", ve.Field, field)
	}
}

// A nil entry in any import section is refused up front with its index,
// instead of panicking in the goroutine that queues the work.
func TestBatchImport_NilEntryIsRefusedWithItsIndex(t *testing.T) {
	ctx := context.Background()
	bm := NewBatchManager(BatchManagerOptions{})
	opts := BatchImportOptions{DryRun: true}

	res, err := bm.ImportUsers(ctx, "t", []*UserImport{{Email: "a@example.com", Username: "a"}, nil}, opts)
	assertNilEntryRefused(t, err, "users[1]")
	if res != nil {
		t.Fatalf("result = %+v; want none, nothing may start", res)
	}

	res, err = bm.ImportRoles(ctx, "t", []*RoleImport{nil, {Name: "r"}}, opts)
	assertNilEntryRefused(t, err, "roles[0]")
	if res != nil {
		t.Fatalf("result = %+v; want none", res)
	}

	res, err = bm.ImportPolicies(ctx, "t", []*PolicyImport{{}, {}, nil}, opts)
	assertNilEntryRefused(t, err, "policies[2]")
	if res != nil {
		t.Fatalf("result = %+v; want none", res)
	}
}

// ImportAll refuses the whole request before importing any section, so a nil
// role does not leave the users ahead of it written.
func TestBatchImport_ImportAllRefusesANilEntryBeforeAnySection(t *testing.T) {
	bm := NewBatchManager(BatchManagerOptions{})
	res, err := bm.ImportAll(context.Background(), &BatchImportRequest{
		TenantID: "t",
		Users:    []*UserImport{{Email: "a@example.com", Username: "a"}},
		Roles:    []*RoleImport{{Name: "r"}, nil},
		Options:  BatchImportOptions{DryRun: true},
	})
	assertNilEntryRefused(t, err, "roles[1]")
	if res != nil {
		t.Fatalf("result = %+v; want none, no section may run", res)
	}
}
