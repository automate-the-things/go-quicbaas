package fleet

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
)

// TestConfig_Validate_PluginHost: a node agent with the host turned on is
// refused exactly in a build without it.
func TestConfig_Validate_PluginHost(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		cfg := &Config{
			ServerAddr:    "https://control.test:8443",
			TenantID:      "tenant-a",
			BindAddr:      "127.0.0.1:9091",
			Backends:      []BackendKind{BackendACP},
			SandboxPolicy: orchestration.SandboxPolicyRequired,
			WorkDir:       t.TempDir(),
			NodeCertFile:  "node.crt",
			NodeKeyFile:   "node.key",
			ServerCAFile:  "ca.crt",
			PluginHost:    pluginhost.Config{Enabled: enabled},
		}
		err := cfg.Validate()
		if enabled && !pluginhost.Compiled {
			if !errors.Is(err, pluginhost.ErrNotBuilt) {
				t.Errorf("Validate with the host on in a build without it = %v, want ErrNotBuilt", err)
			}
		} else if err != nil {
			t.Errorf("Validate with enabled=%t: %v", enabled, err)
		}
	}
}
