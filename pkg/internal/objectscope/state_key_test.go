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
