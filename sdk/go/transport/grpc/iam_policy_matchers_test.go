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

package grpc

import (
	"reflect"
	"testing"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// TestStructuredPolicyResponseRoundTripsMatchers reads a structured policy
// back from its stored YAML and checks every rule keeps its action and
// resource matchers.
func TestStructuredPolicyResponseRoundTripsMatchers(t *testing.T) {
	t.Parallel()
	spec := []byte(`spec:
  rules:
    - name: read-orders
      effect: allow
      priority: 10
      actions: ["data:read"]
      resources: ["orders://*"]
    - name: no-delete
      effect: deny
      priority: 20
      actions: ["data:delete", "data:purge"]
      resources: ["orders://*"]
`)

	got := convertProtoPolicyToSDK(&iampb.Policy{Name: "p", TenantId: "t1", SpecYaml: spec})
	if got == nil {
		t.Fatal("convertProtoPolicyToSDK() = nil, want a policy")
	}
	if want := plainSDKRules(); !reflect.DeepEqual(got.Rules, want) {
		t.Fatalf("rules = %+v, want %+v", got.Rules, want)
	}
}

func TestStructuredPolicyResponseRuleWithoutMatchers(t *testing.T) {
	t.Parallel()
	spec := []byte("spec:\n  rules:\n    - name: empty\n      effect: deny\n")

	got := convertProtoPolicyToSDK(&iampb.Policy{Name: "p", SpecYaml: spec})
	if len(got.Rules) != 1 {
		t.Fatalf("rules = %+v, want one", got.Rules)
	}
	if got.Rules[0].Actions != nil || got.Rules[0].Resources != nil {
		t.Fatalf("rule = %+v, want no matchers", got.Rules[0])
	}
}
