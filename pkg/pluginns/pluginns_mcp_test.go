//go:build mcp

package pluginns_test

import (
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

func TestDerive_MCPPrefixMatchesToolName(t *testing.T) {
	for _, c := range []struct {
		id  string
		pub pluginns.Publisher
	}{
		{"quicbaas.okta", pluginns.PublisherOurs},
		{"com.example.billing", pluginns.PublisherOutside},
		{"com.my-corp.cost-report", pluginns.PublisherOutside},
	} {
		n, err := pluginns.Derive(c.id, c.pub)
		if err != nil {
			t.Fatalf("Derive(%q): %v", c.id, err)
		}
		// The registry name of a tool is <package less version>.<tool>; the
		// transport writes it through mcp.ToolName.
		registry := strings.TrimSuffix(n.ProtoPackage, ".v1") + ".list"
		if got := mcp.ToolName(registry); got != n.MCPToolPrefix+"list" {
			t.Fatalf("ToolName(%q) = %q, want prefix %q", registry, got, n.MCPToolPrefix)
		}
	}
}
