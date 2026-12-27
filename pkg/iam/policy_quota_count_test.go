package iam

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// seedPolicyQuotaTenant stores a tenant and its quota record with the given
// policy limit.
func seedPolicyQuotaTenant(t *testing.T, s *BackendStorage, tenantID string, maxPolicies int64) {
	t.Helper()
	ctx := context.Background()
	if err := s.CreateTenant(ctx, &Tenant{ID: tenantID, Name: tenantID}); err != nil {
		t.Fatalf("CreateTenant %s: %v", tenantID, err)
	}
	if err := s.UpdateQuota(ctx, tenantID, &TenantQuota{MaxPolicies: maxPolicies}); err != nil {
		t.Fatalf("UpdateQuota %s: %v", tenantID, err)
	}
}

func quotaTestPolicy(tenantID, name string) *Policy {
	return &Policy{
		APIVersion: PolicyYAMLAPIVersion,
		Kind:       "Policy",
		Metadata:   PolicyMetadata{Name: name, Tenant: tenantID},
		Spec: PolicySpec{
			Subjects: SubjectSelector{Authenticated: true},
			Rules: []Rule{{
				Name: "allow-read", Effect: EffectAllow, Priority: 100,
				Actions: []string{"read"}, Resources: []string{"/test/*"},
			}},
		},
	}
}

// The policy limit is applied to the policies a tenant holds. No policy
// write updates the quota record's usage counter, so a gate that read the
// counter admitted every create past the limit.
func TestCreatePolicy_LimitCountsStoredPolicies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	seedPolicyQuotaTenant(t, s, "quota-a", 2)
	engine := NewPolicyEngine(PolicyEngineOptions{Storage: s, Quota: NewDefaultTenantManager(s)})

	for _, name := range []string{"p1", "p2"} {
		if err := engine.CreatePolicy(ctx, "quota-a", quotaTestPolicy("quota-a", name)); err != nil {
			t.Fatalf("create %s under the limit: %v", name, err)
		}
	}

	err := engine.CreatePolicy(ctx, "quota-a", quotaTestPolicy("quota-a", "p3"))
	var exceeded *QuotaExceededError
	if !errors.As(err, &exceeded) {
		t.Fatalf("a third create past a limit of 2 = %v, want QuotaExceededError", err)
	}
	if exceeded.Resource != QuotaResourcePolicies || exceeded.Limit != 2 || exceeded.Current != 2 {
		t.Fatalf("refusal = %+v, want policies limit 2 current 2", exceeded)
	}
	if _, getErr := s.GetPolicy(ctx, "quota-a", "p3"); getErr == nil {
		t.Fatal("the refused policy was stored")
	}

	// Deleting a policy makes room for one more.
	if err := engine.DeletePolicy(ctx, "quota-a", "p1"); err != nil {
		t.Fatalf("delete p1: %v", err)
	}
	if err := engine.CreatePolicy(ctx, "quota-a", quotaTestPolicy("quota-a", "p3")); err != nil {
		t.Fatalf("create after a delete freed room: %v", err)
	}
}

// Another tenant's policies never count against a tenant's limit.
func TestCreatePolicy_LimitCountsOnlyTheTenantsOwnPolicies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	seedPolicyQuotaTenant(t, s, "quota-a", 1)
	seedPolicyQuotaTenant(t, s, "quota-b", 0)
	engine := NewPolicyEngine(PolicyEngineOptions{Storage: s, Quota: NewDefaultTenantManager(s)})

	for _, name := range []string{"b1", "b2", "b3"} {
		if err := engine.CreatePolicy(ctx, "quota-b", quotaTestPolicy("quota-b", name)); err != nil {
			t.Fatalf("create %s in the unlimited tenant: %v", name, err)
		}
	}
	if err := engine.CreatePolicy(ctx, "quota-a", quotaTestPolicy("quota-a", "a1")); err != nil {
		t.Fatalf("the first policy of quota-a was refused for quota-b's policies: %v", err)
	}
	var exceeded *QuotaExceededError
	if err := engine.CreatePolicy(ctx, "quota-a", quotaTestPolicy("quota-a", "a2")); !errors.As(err, &exceeded) {
		t.Fatalf("a second policy past quota-a's limit of 1 = %v, want QuotaExceededError", err)
	}
}

// listFailingPolicyStorage fails every policy list, as an unreadable store.
type listFailingPolicyStorage struct {
	*BackendStorage
	err error
}

func (f *listFailingPolicyStorage) ListPolicies(context.Context, string, ListOptions) ([]*Policy, error) {
	return nil, f.err
}

// A create whose tenant's policies cannot be counted is refused with the
// store's error, and nothing is stored.
func TestCreatePolicy_UncountablePoliciesRefuseTheCreate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	seedPolicyQuotaTenant(t, s, "quota-a", 5)
	cause := errors.New("scan failed")
	engine := NewPolicyEngine(PolicyEngineOptions{
		Storage: &listFailingPolicyStorage{BackendStorage: s, err: cause},
		Quota:   NewDefaultTenantManager(s),
	})

	err := engine.CreatePolicy(ctx, "quota-a", quotaTestPolicy("quota-a", "p1"))
	if !errors.Is(err, cause) {
		t.Fatalf("create with an unreadable policy store = %v, want the store's error", err)
	}
	if _, getErr := s.GetPolicy(ctx, "quota-a", "p1"); getErr == nil {
		t.Fatal("a policy was stored although its tenant's policies could not be counted")
	}
}
