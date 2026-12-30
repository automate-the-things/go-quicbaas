package serviceplane

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
)

// TestPlacementRequest_TheInstanceIsTheWorkloadAndTheServiceTheGroup proves
// the manifest's placement reaches the engine in the engine's own terms,
// once per instance, grouped by the service's full name.
func TestPlacementRequest_TheInstanceIsTheWorkloadAndTheServiceTheGroup(t *testing.T) {
	m := validManifest()
	m.Namespace = "shop"
	m.Placement = Placement{
		Constraints:  []placement.Constraint{{Key: "zone", Operator: placement.OperatorIn, Values: []string{"a", "b"}}, {Key: "gpu", Operator: placement.OperatorDoesNotExist}},
		Affinity:     []placement.AffinityTerm{{Group: "db.shop", Weight: 50}},
		AntiAffinity: []placement.AffinityTerm{{Group: "batch.default", Required: true}},
		Spread:       &placement.SpreadConstraint{TopologyKey: "zone", MaxSkew: 1, Required: true},
		Strategy:     placement.StrategyBinPack,
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	req, err := m.PlacementRequest("web.shop-1")
	if err != nil {
		t.Fatalf("PlacementRequest: %v", err)
	}
	if req.WorkloadID != "web.shop-1" || req.Group != "web.shop" {
		t.Fatalf("workload %q group %q, want web.shop-1 and web.shop", req.WorkloadID, req.Group)
	}
	if req.Resources[PlacementResourceCPU] != 500 || req.Resources[PlacementResourceMemory] != 256<<20 {
		t.Fatalf("resources = %v", req.Resources)
	}
	if len(req.Constraints) != 2 || req.Constraints[0].Values[1] != "b" || req.Constraints[1].Operator != placement.OperatorDoesNotExist {
		t.Fatalf("constraints = %+v", req.Constraints)
	}
	if len(req.Affinity) != 1 || req.Affinity[0].Group != "db.shop" || len(req.AntiAffinity) != 1 || !req.AntiAffinity[0].Required {
		t.Fatalf("affinity %+v anti-affinity %+v", req.Affinity, req.AntiAffinity)
	}
	if req.Spread == nil || *req.Spread != *m.Placement.Spread || req.Spread == m.Placement.Spread {
		t.Fatalf("spread = %+v, want a copy of the manifest's", req.Spread)
	}
	if req.Strategy != placement.StrategyBinPack {
		t.Fatalf("strategy = %q", req.Strategy)
	}
	if err := placement.ValidatePlacementRequest(req); err != nil {
		t.Fatalf("the engine refuses the request: %v", err)
	}
}

// TestPlacementRequest_StrategyDefaultsToSpread: the descriptor schema's
// default is spread, while the engine's empty strategy is binpack.
func TestPlacementRequest_StrategyDefaultsToSpread(t *testing.T) {
	m := validManifest()
	m.Placement = Placement{}
	req, err := m.PlacementRequest("web.default-0")
	if err != nil {
		t.Fatalf("PlacementRequest: %v", err)
	}
	if req.Strategy != placement.StrategySpread || req.Group != "web.default" {
		t.Fatalf("strategy %q group %q, want spread and web.default", req.Strategy, req.Group)
	}
}

// TestManifest_ValidateRefusesAPlacementTheEngineRefuses drives each
// refusal of the placement section through Validate and PlacementRequest.
func TestManifest_ValidateRefusesAPlacementTheEngineRefuses(t *testing.T) {
	cases := map[string]struct {
		field string
		p     Placement
	}{
		"unknown operator":      {"placement", Placement{Constraints: []placement.Constraint{{Key: "zone", Operator: "Near", Values: []string{"a"}}}}},
		"exists with values":    {"placement", Placement{Constraints: []placement.Constraint{{Key: "zone", Operator: placement.OperatorExists, Values: []string{"a"}}}}},
		"in without values":     {"placement", Placement{Constraints: []placement.Constraint{{Key: "zone", Operator: placement.OperatorIn}}}},
		"weight out of range":   {"placement", Placement{Affinity: []placement.AffinityTerm{{Group: "db.default", Weight: 101}}}},
		"spread skew below one": {"placement", Placement{Spread: &placement.SpreadConstraint{TopologyKey: "zone", MaxSkew: 0}}},
		"spread without key":    {"placement", Placement{Spread: &placement.SpreadConstraint{MaxSkew: 1}}},
		"unknown strategy":      {"placement", Placement{Strategy: "random"}},
		"group not a full name": {"placement.affinity", Placement{Affinity: []placement.AffinityTerm{{Group: "db", Weight: 10}}}},
		"group not dns labels":  {"placement.anti_affinity", Placement{AntiAffinity: []placement.AffinityTerm{{Group: "DB.default", Required: true}}}},
		"group is the service":  {"placement.anti_affinity", Placement{AntiAffinity: []placement.AffinityTerm{{Group: "web.default", Required: true}}}},
		"affinity to itself":    {"placement.affinity", Placement{Affinity: []placement.AffinityTerm{{Group: "web.default", Weight: 10}}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := validManifest()
			m.Placement = tc.p
			err := m.Validate()
			var me *ManifestError
			if !errors.As(err, &me) || me.Field != tc.field {
				t.Fatalf("Validate = %v, want a ManifestError on %s", err, tc.field)
			}
			if _, err := m.PlacementRequest("web.default-0"); !errors.As(err, &me) || me.Field != tc.field {
				t.Fatalf("PlacementRequest = %v, want a ManifestError on %s", err, tc.field)
			}
		})
	}
}

// TestPlacementRequest_RefusesAnEmptyInstance: an instance with no name is
// never handed to the engine.
func TestPlacementRequest_RefusesAnEmptyInstance(t *testing.T) {
	var me *ManifestError
	if _, err := validManifest().PlacementRequest(" "); !errors.As(err, &me) || me.Field != "placement" {
		t.Fatalf("PlacementRequest(\" \") = %v, want a ManifestError on placement", err)
	}
}

// TestPlacement_JSONUsesTheEngineFieldNames: the signed manifest carries
// the engine's field names, and the old node selector is not a field.
func TestPlacement_JSONUsesTheEngineFieldNames(t *testing.T) {
	m := validManifest()
	m.Placement.AntiAffinity = []placement.AffinityTerm{{Group: "db.default", Required: true}}
	m.Placement.Spread = &placement.SpreadConstraint{TopologyKey: "zone", MaxSkew: 2}
	m.Placement.Strategy = placement.StrategySpread
	b, err := json.Marshal(m.Placement)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := string(b)
	for _, want := range []string{`"constraints":[{"key":"zone","operator":"In","values":["a"]}]`, `"anti_affinity":[{"group":"db.default","required":true}]`, `"spread":{"topology_key":"zone","max_skew":2}`, `"strategy":"spread"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("placement JSON %s lacks %s", got, want)
		}
	}
	var back Placement
	if err := json.Unmarshal([]byte(`{"node_selector":{"zone":"a"}}`), &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(back.Constraints) != 0 || back.Spread != nil {
		t.Fatalf("a node selector became a placement: %+v", back)
	}
}
