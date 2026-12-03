package objectscope

import (
	"context"
	"testing"
)

func TestRegistryScopeMarker(t *testing.T) {
	ctx := context.Background()
	if IsRegistryScope(ctx) {
		t.Fatal("plain context carries the registry marker")
	}
	if !IsRegistryScope(WithRegistryScope(ctx)) {
		t.Fatal("WithRegistryScope did not set the marker")
	}
}
