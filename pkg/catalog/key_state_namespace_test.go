package catalog

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
)

// TestParseKey_StateNamespace: the state namespace is admitted, plain and
// tenant-scoped, while every other underscore namespace stays refused, so
// no ordinary object can have been stored under it.
func TestParseKey_StateNamespace(t *testing.T) {
	for _, key := range []string{
		objectscope.StateKeyspace + "prod",
		TenantNamespacePrefix + "t1/" + objectscope.StateKeyspace + "prod",
	} {
		if _, err := ParseKey(key); err != nil {
			t.Fatalf("ParseKey(%q): %v", key, err)
		}
	}
	for _, ns := range []string{"_other", "_tfstatex", "_"} {
		if IsValidNamespace(ns) {
			t.Fatalf("IsValidNamespace(%q) = true", ns)
		}
	}
}
