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

package documents

import (
	"context"
	"encoding/json"
	"errors"
	"testing"


	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// TestService_WorkloadNetworkRoundTrip: the documents service signs, stores,
// verifies and serves a workload-network document, and refuses an invalid one.
func TestService_WorkloadNetworkRoundTrip(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, &fakeKeys{})
	spec := `{"selector":{"matchLabels":{"app":"api"}},"ingress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":8443}]}]}`
	doc := policy.Document{Kind: policy.KindWorkloadNetwork, Name: "api", Version: 1, Spec: json.RawMessage(spec)}
	if _, err := svc.Put(ctx, "acme", doc); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := svc.Get(ctx, "acme", policy.KindWorkloadNetwork, "api")
	if err != nil || string(got.Spec) != spec || got.Version != 1 {
		t.Fatalf("get = %+v, %v", got, err)
	}
	bad := policy.Document{Kind: policy.KindWorkloadNetwork, Name: "bad", Version: 1, Spec: json.RawMessage(`{"ingress":[]}`)}
	if _, err := svc.Put(ctx, "acme", bad); !errors.Is(err, policy.ErrInvalidSpec) {
		t.Fatalf("put without a selector = %v, want ErrInvalidSpec", err)
	}
}
