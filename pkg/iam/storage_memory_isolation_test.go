package iam

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A caller that changes the registration record of a tenant it created or
// listed must not change the stored record.
func TestMemoryStorage_TenantRegistrationIsCopied(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStorage()
	expires := time.Now().Add(time.Hour).UTC()
	in := &Tenant{ID: "t1", SelfRegistration: &TenantSelfRegistration{ID: "reg-1", Expires: expires}}
	if err := m.CreateTenant(ctx, in); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	in.SelfRegistration.ID = "changed-by-creator"
	in.SelfRegistration.Holder = "creator"

	listed, err := m.ListTenants(ctx, ListOptions{})
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListTenants = %v, %v; want one tenant", listed, err)
	}
	listed[0].SelfRegistration.ID = "changed-by-lister"
	listed[0].SelfRegistration.Holder = "lister"

	got, err := m.GetTenant(ctx, "t1")
	if err != nil {
		t.Fatalf("GetTenant: %v", err)
	}
	if got.SelfRegistration == nil || got.SelfRegistration.ID != "reg-1" || got.SelfRegistration.Holder != "" {
		t.Fatalf("stored registration = %+v; want the record as created", got.SelfRegistration)
	}
}

// Paging through tenants, policies and applications with an offset visits
// every record exactly once, however the maps iterate.
func TestMemoryStorage_OffsetPagesVisitEveryRecordOnce(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStorage()
	const n = 23
	for i := 0; i < n; i++ {
		if err := m.CreateTenant(ctx, &Tenant{ID: fmt.Sprintf("tenant-%02d", i)}); err != nil {
			t.Fatalf("CreateTenant: %v", err)
		}
		if err := m.CreatePolicy(ctx, "t", &Policy{Metadata: PolicyMetadata{Name: fmt.Sprintf("policy-%02d", i), Tenant: "t"}}); err != nil {
			t.Fatalf("CreatePolicy: %v", err)
		}
		if err := m.CreateApp(ctx, &Application{ClientID: fmt.Sprintf("app-%02d", i), TenantID: "t"}); err != nil {
			t.Fatalf("CreateApp: %v", err)
		}
	}

	pageAll := func(name string, page func(offset int) ([]string, error)) {
		t.Helper()
		seen := map[string]int{}
		for offset := 0; offset < n+5; offset += 4 {
			keys, err := page(offset)
			if err != nil {
				t.Fatalf("%s offset %d: %v", name, offset, err)
			}
			for _, k := range keys {
				seen[k]++
			}
		}
		if len(seen) != n {
			t.Fatalf("%s: paged %d distinct records, want %d", name, len(seen), n)
		}
		for k, c := range seen {
			if c != 1 {
				t.Fatalf("%s: %s listed %d times", name, k, c)
			}
		}
	}

	for round := 0; round < 5; round++ {
		pageAll("tenants", func(offset int) ([]string, error) {
			ts, err := m.ListTenants(ctx, ListOptions{Offset: offset, Limit: 4})
			var keys []string
			for _, x := range ts {
				keys = append(keys, x.ID)
			}
			return keys, err
		})
		pageAll("policies", func(offset int) ([]string, error) {
			ps, err := m.ListPolicies(ctx, "t", ListOptions{Offset: offset, Limit: 4})
			var keys []string
			for _, x := range ps {
				keys = append(keys, x.Metadata.Name)
			}
			return keys, err
		})
		pageAll("apps", func(offset int) ([]string, error) {
			as, err := m.ListApps(ctx, "t", ListOptions{Offset: offset, Limit: 4})
			var keys []string
			for _, x := range as {
				keys = append(keys, x.ClientID)
			}
			return keys, err
		})
	}
}
