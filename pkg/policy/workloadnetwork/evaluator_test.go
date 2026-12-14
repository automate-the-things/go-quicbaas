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

package workloadnetwork

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

type hmacKey []byte

func (k hmacKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, k)
	m.Write(payload)
	return "test", m.Sum(nil), nil
}

func (k hmacKey) Verify(ctx context.Context, tenant, _ string, payload, sig []byte) error {
	_, want, _ := k.Sign(ctx, tenant, payload)
	if !hmac.Equal(want, sig) {
		return errors.New("mismatch")
	}
	return nil
}

// The model's own example (§4).
const example = `{
  "selector": {"matchLabels": {"app": "api"}, "namespace": "default"},
  "ingress": [
    {"peers": [{"selector": {"matchLabels": {"app": "web"}}}],
     "ports": [{"protocol": "TCP", "port": 8443}]}
  ],
  "egress": [
    {"peers": [{"identity": "spiffe://tenant.example/svc/db.default"}],
     "ports": [{"protocol": "TCP", "port": 5432}]},
    {"peers": [{"cidr": "10.0.0.0/8"}, {"cidr": "2001:db8::/32"}],
     "ports": [{"protocol": "UDP", "port": 53, "endPort": 54}]}
  ]
}`

func TestWorkloadNetworkLoadsTheModelExample(t *testing.T) {
	ctx := context.Background()
	key := hmacKey("workload-network-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindWorkloadNetwork, Name: "api", Tenant: "acme", Version: 1, Spec: json.RawMessage(example),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := e.Evaluate(ctx, l, nil); !errors.Is(err, ErrNotEnforcedHere) {
		t.Fatalf("Evaluate = %v, want ErrNotEnforcedHere", err)
	}
}

func TestWorkloadNetworkValidateRefusals(t *testing.T) {
	cases := map[string]string{
		"no selector":           `{"ingress":[]}`,
		"unknown field":         `{"selector":{},"ingres":[]}`,
		"empty label key":       `{"selector":{"matchLabels":{"":"x"}}}`,
		"rule without peers":    `{"selector":{},"ingress":[{"peers":[]}]}`,
		"peer with two forms":   `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8","identity":"spiffe://t/svc/a.b"}]}]}`,
		"peer with no form":     `{"selector":{},"egress":[{"peers":[{}]}]}`,
		"bad cidr":              `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0"}]}]}`,
		"identity not spiffe":   `{"selector":{},"egress":[{"peers":[{"identity":"db.default"}]}]}`,
		"identity not a svc":    `{"selector":{},"egress":[{"peers":[{"identity":"spiffe://t/agent/x"}]}]}`,
		"protocol":              `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"protocol":"SCTP","port":1}]}]}`,
		"port zero":             `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":0}]}]}`,
		"port missing":          `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"protocol":"TCP"}]}]}`,
		"port too high":         `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":65536}]}]}`,
		"endPort below port":    `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":80,"endPort":79}]}]}`,
		"spec not an object":    `[]`,
		"data after the object": `{"selector":{}} {}`,
	}
	for name, spec := range cases {
		if err := (Evaluator{}).Validate(json.RawMessage(spec)); err == nil {
			t.Errorf("%s: Validate(%s) = nil, want a refusal", name, spec)
		}
	}
	if err := (Evaluator{}).Validate(json.RawMessage(`{"selector":{}}`)); err != nil {
		t.Errorf("an empty selector (every unit) with no rules: %v", err)
	}
}
