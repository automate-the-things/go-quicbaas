package objectscope

import (
	"context"
	"testing"
)

func TestStateKeyspace(t *testing.T) {
	if !IsStateKey(StateKeyspace + "prod") {
		t.Fatal("a key under the state keyspace is not a state key")
	}
	for _, key := range []string{"tfstate:prod", "prod", "_tfstatex:prod", RegistryKeyspace + "x"} {
		if IsStateKey(key) {
			t.Fatalf("IsStateKey(%q) = true", key)
		}
	}
	if IsStateScope(context.Background()) {
		t.Fatal("an unmarked context carries the state scope")
	}
	if !IsStateScope(WithStateScope(context.Background())) {
		t.Fatal("WithStateScope does not mark the context")
	}
	if IsRegistryScope(WithStateScope(context.Background())) {
		t.Fatal("the state scope carries the registry marker")
	}
}


// TestIsStateKey_TenantQualified: a state key is one in every form the
// catalog accepts, the tenant-qualified tenant/{tenant}/_tfstate:{name}
// included, which a system-scope caller passes through unscoped.
func TestIsStateKey_TenantQualified(t *testing.T) {
	for _, key := range []string{
		StateKeyspace + "prod",
		"tenant/t1/" + StateKeyspace + "prod",
		"tenant/acme-co/" + StateKeyspace + "a/b",
	} {
		if !IsStateKey(key) {
			t.Errorf("IsStateKey(%q) = false", key)
		}
	}
	for _, key := range []string{
		"tenant/t1/tfstate:prod",
		"tenant/t1/_tfstatex:prod",
		"tenant/" + StateKeyspace + "prod",
		"tenant/t1/x/" + StateKeyspace + "prod",
		"ns:tenant/t1/" + StateKeyspace + "prod",
		"tenant/t1/" + StateNamespace,
	} {
		if IsStateKey(key) {
			t.Errorf("IsStateKey(%q) = true", key)
		}
	}
}
