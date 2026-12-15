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

package buildgates

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// TestTenantBarrierHarness_AuthzGateOn pins the seal-enabled tenantbarrier
// harness (test/integration/quicbaas-tenantbarrier.yaml) to the default-deny
// authorization gate, the posture of the shared integration cluster. With the
// gate off (require_authz false plus the insecure_dev_mode escape) no bearer
// is authenticated into the request context, so the per-tenant barrier
// service and the tenant-scoped IAM routes refuse every caller and the whole
// suite fails on 403s.
func TestTenantBarrierHarness_AuthzGateOn(t *testing.T) {
	raw := readRepoFile(t, "test", "integration", "quicbaas-tenantbarrier.yaml")

	var cfg struct {
		Security map[string]any `yaml:"security"`
	}
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("parse quicbaas-tenantbarrier.yaml: %v", err)
	}
	if cfg.Security == nil {
		t.Fatalf("quicbaas-tenantbarrier.yaml: no security section")
	}

	authz, ok := cfg.Security["require_authz"].(bool)
	if !ok || !authz {
		t.Errorf("quicbaas-tenantbarrier.yaml: security.require_authz = %#v, want the bool true", cfg.Security["require_authz"])
	}

	if v, present := cfg.Security["insecure_dev_mode"]; present {
		if b, isBool := v.(bool); !isBool || b {
			t.Errorf("quicbaas-tenantbarrier.yaml: security.insecure_dev_mode = %#v, want absent or false", v)
		}
	}
}
