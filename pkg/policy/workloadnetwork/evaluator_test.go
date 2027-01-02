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
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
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
	api := Unit{Tenant: "acme", Labels: map[string]string{"app": "api", "tier": "1"}, Namespace: "default"}
	web := Unit{Tenant: "acme", Labels: map[string]string{"app": "web"}, Namespace: "edge"}
	db := Unit{Tenant: "acme", Identity: "spiffe://tenant.example/svc/db.default"}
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
		{"unit in another namespace", Flow{Direction: Ingress, Unit: Unit{Tenant: "acme", Labels: api.Labels, Namespace: "x"}, Peer: web, Port: 8443}, false},
	}
	for _, c := range cases {
		d, err := (Evaluator{}).EvaluateFor(context.Background(), "acme", json.RawMessage(modelSpec), c.flow)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d.Allow != c.allow {
			t.Errorf("%s: Allow = %v (%s), want %v", c.name, d.Allow, d.Reason, c.allow)
		}
	}
	if _, err := (Evaluator{}).EvaluateFor(context.Background(), "acme", json.RawMessage(modelSpec), "nope"); err == nil {
		t.Error("an input that is not a Flow was decided")
	}
	if _, err := (Evaluator{}).EvaluateFor(context.Background(), "acme", json.RawMessage(modelSpec), Flow{Direction: "sideways", Port: 1}); err == nil {
		t.Error("an unknown direction was decided")
	}
}

// TestDecisionsAreBoundToTheDocumentTenant pins that no selector or identity
// reaches across tenants: a unit or peer of another tenant with matching
// labels or service name is never allowed, an identity of another tenant is
// refused at validation, and a decision without a tenant is refused.
func TestDecisionsAreBoundToTheDocumentTenant(t *testing.T) {
	ctx := context.Background()
	ev := Evaluator{}
	api := Unit{Tenant: "acme", Labels: map[string]string{"app": "api"}, Namespace: "default"}
	web := Unit{Tenant: "acme", Labels: map[string]string{"app": "web"}, Namespace: "edge"}
	foreignWeb := web
	foreignWeb.Tenant = "globex"
	foreignAPI := api
	foreignAPI.Tenant = "globex"
	noTenantWeb := web
	noTenantWeb.Tenant = ""
	foreignDB := Unit{Identity: "spiffe://tenant.example/tenant/globex/svc/db.default"}
	liarDB := Unit{Tenant: "acme", Identity: "spiffe://tenant.example/tenant/globex/svc/db.default"}
	shortForeignDB := Unit{Tenant: "globex", Identity: "spiffe://tenant.example/svc/db.default"}
	for name, f := range map[string]Flow{
		"selector peer of another tenant": {Direction: Ingress, Unit: api, Peer: foreignWeb, Port: 8443},
		"selector peer of no tenant":      {Direction: Ingress, Unit: api, Peer: noTenantWeb, Port: 8443},
		"unit of another tenant":          {Direction: Ingress, Unit: foreignAPI, Peer: web, Port: 8443},
		"identity of another tenant":      {Direction: Egress, Unit: api, Peer: foreignDB, Port: 5432},
		"identity disagreeing with unit":  {Direction: Egress, Unit: api, Peer: liarDB, Port: 5432},
		"short identity of another unit":  {Direction: Egress, Unit: api, Peer: shortForeignDB, Port: 5432},
	} {
		d, err := ev.EvaluateFor(ctx, "acme", json.RawMessage(modelSpec), f)
		if err != nil || d.Allow {
			t.Errorf("%s: %+v, %v; want a denial", name, d, err)
		}
	}
	foreignRule := `{"selector":{},"egress":[{"peers":[{"identity":"spiffe://td/tenant/globex/svc/db.default"}]}]}`
	if err := ev.ValidateFor("acme", json.RawMessage(foreignRule)); err == nil {
		t.Error("ValidateFor accepted an identity peer of another tenant")
	}
	if err := ev.ValidateFor("globex", json.RawMessage(foreignRule)); err != nil {
		t.Errorf("ValidateFor of the identity's own tenant = %v", err)
	}
	if err := ev.ValidateFor("", json.RawMessage(modelSpec)); err == nil {
		t.Error("ValidateFor without a tenant was accepted")
	}
	if _, err := ev.Evaluate(ctx, json.RawMessage(modelSpec), Flow{Direction: Ingress, Unit: api, Peer: web, Port: 8443}); err == nil {
		t.Error("Evaluate without the document tenant decided a flow")
	}
}

// TestIdentityMatchesTheIssuedServiceIdentity pins that a rule naming a
// service, in the policy model's short spelling or the issued one, matches
// the SPIFFE ID the service plane issues to that service (grants.SPIFFEID).
func TestIdentityMatchesTheIssuedServiceIdentity(t *testing.T) {
	ctx := context.Background()
	issued := grants.SPIFFEID("td.example", &serviceplane.Manifest{Tenant: "acme", Name: "db", Namespace: "data"})
	other := grants.SPIFFEID("td.example", &serviceplane.Manifest{Tenant: "acme", Name: "db", Namespace: "other"})
	api := Unit{Tenant: "acme", Labels: map[string]string{"app": "api"}}
	for _, id := range []string{"spiffe://td.example/svc/db.data", "spiffe://td.example/tenant/acme/svc/db.data"} {
		spec := `{"selector":{"matchLabels":{"app":"api"}},"egress":[{"peers":[{"identity":"` + id + `"}],"ports":[{"port":5432}]}]}`
		if err := (Evaluator{}).ValidateFor("acme", json.RawMessage(spec)); err != nil {
			t.Fatalf("ValidateFor(%s) = %v", id, err)
		}
		d, err := (Evaluator{}).EvaluateFor(ctx, "acme", json.RawMessage(spec), Flow{Direction: Egress, Unit: api, Peer: Unit{Identity: issued}, Port: 5432})
		if err != nil || !d.Allow {
			t.Errorf("rule %s against issued %s = %+v, %v; want allow", id, issued, d, err)
		}
		d, err = (Evaluator{}).EvaluateFor(ctx, "acme", json.RawMessage(spec), Flow{Direction: Egress, Unit: api, Peer: Unit{Identity: other}, Port: 5432})
		if err != nil || d.Allow {
			t.Errorf("rule %s against %s = %+v, %v; want deny", id, other, d, err)
		}
	}
}

// TestIssuedIdentityOfAnotherTenantIsDenied: the service plane issues the
// tenant as the trust domain, so a rule of tenant acme never matches the
// service of the same name that another tenant runs, whatever tenant the
// unit's record names.
func TestIssuedIdentityOfAnotherTenantIsDenied(t *testing.T) {
	foreign := grants.SPIFFEID("td.example", &serviceplane.Manifest{Tenant: "globex", Name: "db", Namespace: "data"})
	api := Unit{Tenant: "acme", Labels: map[string]string{"app": "api"}}
	for _, id := range []string{"spiffe://td.example/svc/db.data", "spiffe://td.example/tenant/acme/svc/db.data"} {
		spec := `{"selector":{"matchLabels":{"app":"api"}},"egress":[{"peers":[{"identity":"` + id + `"}],"ports":[{"port":5432}]}]}`
		for _, recorded := range []string{"", "acme", "globex"} {
			d, err := (Evaluator{}).EvaluateFor(context.Background(), "acme", json.RawMessage(spec),
				Flow{Direction: Egress, Unit: api, Peer: Unit{Identity: foreign, Tenant: recorded}, Port: 5432})
			if err != nil || d.Allow {
				t.Errorf("rule %s against %s recorded as %q = %+v, %v; want deny", id, foreign, recorded, d, err)
			}
		}
	}
}

// TestValidateRefusesPresentButWideningFields pins that a default applies
// only to an absent field: a null or empty ports list, a null matchLabels or
// any other null, and an explicit endPort of zero are refused.
func TestValidateRefusesPresentButWideningFields(t *testing.T) {
	for name, spec := range map[string]string{
		"null ports":              `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":null}]}`,
		"empty ports":             `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[]}]}`,
		"empty Ports, other case": `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"Ports":[]}]}`,
		"null matchLabels":        `{"selector":{"matchLabels":null}}`,
		"null peer labels":        `{"selector":{},"ingress":[{"peers":[{"selector":{"matchLabels":null}}]}]}`,
		"endPort zero":            `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":80,"endPort":0}]}]}`,
		"null endPort":            `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":80,"endPort":null}]}]}`,
		"null namespace":          `{"selector":{"namespace":null}}`,
		"string port":             `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":"80"}]}]}`,
	} {
		if err := (Evaluator{}).ValidateFor("acme", json.RawMessage(spec)); err == nil {
			t.Errorf("%s: ValidateFor accepted %s", name, spec)
		}
	}
}

// TestOmittedPortsStillRefuseInvalidFlows pins that the every-port default
// of a rule without ports applies only to a valid flow.
func TestOmittedPortsStillRefuseInvalidFlows(t *testing.T) {
	ctx := context.Background()
	spec := json.RawMessage(`{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}]}]}`)
	unit := Unit{Tenant: "acme"}
	peer := Unit{Addr: netip.MustParseAddr("10.1.2.3")}
	for _, f := range []Flow{{Port: 1}, {Port: 65535, Protocol: "UDP"}} {
		f.Direction, f.Unit, f.Peer = Egress, unit, peer
		if d, err := (Evaluator{}).EvaluateFor(ctx, "acme", spec, f); err != nil || !d.Allow {
			t.Errorf("valid flow %s/%d = %+v, %v; want allow", f.Protocol, f.Port, d, err)
		}
	}
	for _, f := range []Flow{{Port: -1}, {Port: 0}, {Port: 65536}, {Port: 80, Protocol: "SCTP"}, {Port: 80, Protocol: "tcp"}} {
		f.Direction, f.Unit, f.Peer = Egress, unit, peer
		if d, err := (Evaluator{}).EvaluateFor(ctx, "acme", spec, f); err == nil || d.Allow {
			t.Errorf("invalid flow %q/%d = %+v, %v; want refused", f.Protocol, f.Port, d, err)
		}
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
	dns := Unit{Tenant: "acme", Labels: map[string]string{"app": "dns"}, Namespace: "default"}
	foreign, noTenant := dns, dns
	foreign.Tenant, noTenant.Tenant = "globex", ""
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
		{"unit not selected", Listener{Unit: Unit{Tenant: "acme", Namespace: "default"}, Port: 53}, false, "does not select"},
		{"unit of another tenant", Listener{Unit: foreign, Port: 53}, false, "does not select"},
		{"unit of no tenant", Listener{Unit: noTenant, Port: 53}, false, "does not select"},
		{"protocol in lower case", Listener{Unit: dns, Protocol: "tcp", Port: 53}, false, "names no port"},
		{"port above the range", Listener{Unit: dns, Port: 65536}, false, "names no port"},
	}
	for _, c := range cases {
		d, err := (Evaluator{}).EvaluateFor(context.Background(), "acme", json.RawMessage(spec), c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d.Allow != c.allow || !strings.Contains(d.Reason, c.reason) {
			t.Errorf("%s: Allow = %v (%s), want %v (%s)", c.name, d.Allow, d.Reason, c.allow, c.reason)
		}
	}
	listed := Listener{Unit: dns, Port: 53}
	if d, err := (Evaluator{}).Evaluate(context.Background(), json.RawMessage(spec), listed); err == nil || d.Allow {
		t.Errorf("Evaluate without the document tenant = %+v, %v; want refused", d, err)
	}
	if d, err := (Evaluator{}).EvaluateFor(context.Background(), "", json.RawMessage(spec), listed); err == nil || d.Allow {
		t.Errorf("EvaluateFor of an empty tenant = %+v, %v; want refused", d, err)
	}
}
