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
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

const modelSpec = `{
  "selector": {"matchLabels": {"app": "api"}, "namespace": "default"},
  "ingress": [
    {"peers": [{"selector": {"matchLabels": {"app": "web"}}}],
     "ports": [{"protocol": "TCP", "port": 8443}]}
  ],
  "egress": [
    {"peers": [{"identity": "spiffe://tenant.example/svc/db.default"}],
     "ports": [{"protocol": "TCP", "port": 5432}]},
    {"peers": [{"cidr": "10.0.0.0/8"}], "ports": [{"protocol": "UDP", "port": 53, "endPort": 54}]}
  ]
}`

func TestKind(t *testing.T) {
	if got := (Evaluator{}).Kind(); got != policy.KindWorkloadNetwork {
		t.Fatalf("Kind = %q", got)
	}
}

func TestValidateAcceptsTheModelExample(t *testing.T) {
	if err := (Evaluator{}).Validate(json.RawMessage(modelSpec)); err != nil {
		t.Fatalf("Validate(model example) = %v", err)
	}
}

func TestValidateRefusesOutsideTheModel(t *testing.T) {
	for name, spec := range map[string]string{
		"no selector":       `{"ingress":[]}`,
		"unknown field":     `{"selector":{},"deny":[]}`,
		"rule without peer": `{"selector":{},"ingress":[{"peers":[]}]}`,
		"two peer forms":    `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8","identity":"spiffe://t/svc/a.b"}]}]}`,
		"empty peer":        `{"selector":{},"egress":[{"peers":[{}]}]}`,
		"bad identity":      `{"selector":{},"egress":[{"peers":[{"identity":"spiffe://t/svc/a"}]}]}`,
		"bad cidr":          `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/33"}]}]}`,
		"bad protocol":      `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"protocol":"SCTP","port":1}]}]}`,
		"port zero":         `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":0}]}]}`,
		"port too large":    `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":65536}]}]}`,
		"reversed range":    `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":90,"endPort":80}]}]}`,
		"empty label key":   `{"selector":{"matchLabels":{"":"x"}}}`,
	} {
		if err := (Evaluator{}).Validate(json.RawMessage(spec)); err == nil {
			t.Errorf("%s: Validate accepted %s", name, spec)
		}
	}
}

func TestEvaluateDecidesFlows(t *testing.T) {
	api := Unit{Labels: map[string]string{"app": "api", "tier": "1"}, Namespace: "default"}
	web := Unit{Labels: map[string]string{"app": "web"}, Namespace: "edge"}
	db := Unit{Identity: "spiffe://tenant.example/svc/db.default"}
	dns := Unit{Addr: netip.MustParseAddr("10.1.2.3")}
	cases := []struct {
		name  string
		flow  Flow
		allow bool
	}{
		{"ingress from web on 8443", Flow{Direction: Ingress, Unit: api, Peer: web, Port: 8443}, true},
		{"ingress from web on another port", Flow{Direction: Ingress, Unit: api, Peer: web, Port: 80}, false},
		{"ingress over UDP", Flow{Direction: Ingress, Unit: api, Peer: web, Protocol: "UDP", Port: 8443}, false},
		{"egress to db identity", Flow{Direction: Egress, Unit: api, Peer: db, Port: 5432}, true},
		{"egress to db as ingress", Flow{Direction: Ingress, Unit: api, Peer: db, Port: 5432}, false},
		{"egress to cidr in range", Flow{Direction: Egress, Unit: api, Peer: dns, Protocol: "UDP", Port: 54}, true},
		{"unit not selected", Flow{Direction: Ingress, Unit: web, Peer: web, Port: 8443}, false},
		{"unit in another namespace", Flow{Direction: Ingress, Unit: Unit{Labels: api.Labels, Namespace: "x"}, Peer: web, Port: 8443}, false},
	}
	for _, c := range cases {
		d, err := (Evaluator{}).Evaluate(context.Background(), json.RawMessage(modelSpec), c.flow)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d.Allow != c.allow {
			t.Errorf("%s: Allow = %v (%s), want %v", c.name, d.Allow, d.Reason, c.allow)
		}
	}
	if _, err := (Evaluator{}).Evaluate(context.Background(), json.RawMessage(modelSpec), "nope"); err == nil {
		t.Error("an input that is not a Flow was decided")
	}
	if _, err := (Evaluator{}).Evaluate(context.Background(), json.RawMessage(modelSpec), Flow{Direction: "sideways"}); err == nil {
		t.Error("an unknown direction was decided")
	}
}

// TestEvaluateDecidesListener: a host's listener opens only a port an ingress
// rule lists for every client of the listener's family; a rule the listener
// would have to widen does not open it.
func TestEvaluateDecidesListener(t *testing.T) {
	const spec = `{
	  "selector": {"matchLabels": {"app": "dns"}, "namespace": "default"},
	  "ingress": [
	    {"peers": [{"cidr": "0.0.0.0/0"}], "ports": [{"protocol": "UDP", "port": 53}, {"port": 53}]},
	    {"peers": [{"cidr": "10.0.0.0/8"}, {"identity": "spiffe://t.example/svc/a.b"}, {"selector": {}}], "ports": [{"port": 8053}]},
	    {"peers": [{"cidr": "::/0"}], "ports": [{"port": 853}]},
	    {"peers": [{"cidr": "0.0.0.0/0"}]}
	  ],
	  "egress": [{"peers": [{"cidr": "0.0.0.0/0"}], "ports": [{"port": 443}]}]
	}`
	dns := Unit{Labels: map[string]string{"app": "dns"}, Namespace: "default"}
	cases := []struct {
		name   string
		in     Listener
		allow  bool
		reason string
	}{
		{"listed TCP port, protocol absent", Listener{Unit: dns, Port: 53}, true, "rule 0 opens TCP/53"},
		{"listed UDP port", Listener{Unit: dns, Protocol: "UDP", Port: 53}, true, "rule 0 opens UDP/53"},
		{"listed IPv6 port", Listener{Unit: dns, Port: 853, IPv6: true}, true, "rule 2 opens TCP/853"},
		{"IPv4 clients only, asked on IPv6", Listener{Unit: dns, Port: 53, IPv6: true}, false, "names no port"},
		{"narrower clients", Listener{Unit: dns, Port: 8053}, false, ""},
		{"a rule that names no port opens none", Listener{Unit: dns, Port: 9999}, false, "names no port"},
		{"an egress port", Listener{Unit: dns, Port: 443}, false, ""},
		{"port 0", Listener{Unit: dns}, false, ""},
		{"unit not selected", Listener{Unit: Unit{Namespace: "default"}, Port: 53}, false, "does not select"},
	}
	for _, c := range cases {
		d, err := (Evaluator{}).Evaluate(context.Background(), json.RawMessage(spec), c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d.Allow != c.allow || !strings.Contains(d.Reason, c.reason) {
			t.Errorf("%s: Allow = %v (%s), want %v (%s)", c.name, d.Allow, d.Reason, c.allow, c.reason)
		}
	}
}
