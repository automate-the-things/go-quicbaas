package serviceplane

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

func TestManifest_ScaleDefaults(t *testing.T) {
	base := validManifest()
	payload, err := signingPayload(base)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload[len(ManifestDomain):], &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"scale", "rollout"} {
		if _, ok := fields[k]; ok {
			t.Errorf("a manifest without %s signs a %q field", k, k)
		}
	}
	for name, m := range map[string]*Manifest{
		"absent": base,
		"empty": func() *Manifest {
			m := validManifest()
			m.Scale, m.Rollout = &Scale{}, &RolloutSpec{}
			return m
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			if err := m.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if got := m.replicas(); got != 1 {
				t.Errorf("replicas = %d, want 1", got)
			}
			if m.perNode() {
				t.Error("perNode = true, want false")
			}
			if got := m.minAvailable(); got != 0 {
				t.Errorf("minAvailable = %d, want 0", got)
			}
			if got := m.strategy(); got != strategyABSwitch {
				t.Errorf("strategy = %q, want %q", got, strategyABSwitch)
			}
			if got := m.maxSurge(); got != 1 {
				t.Errorf("maxSurge = %d, want 1", got)
			}
			if got := m.maxUnavailable(); got != 0 {
				t.Errorf("maxUnavailable = %d, want 0", got)
			}
			if err := scaleServed(m); err != nil {
				t.Errorf("scaleServed: %v", err)
			}
		})
	}
}

func TestManifest_ScaleValidation(t *testing.T) {
	zone := []placement.Constraint{{Key: "zone", Operator: placement.OperatorIn, Values: []string{"a"}}}
	cases := []struct {
		name  string
		scale *Scale
		ro    *RolloutSpec
		field string // empty: valid
	}{
		{name: "replicas 3", scale: &Scale{Replicas: intp(3)}},
		{name: "replicas 0", scale: &Scale{Replicas: intp(0)}},
		{name: "replicas negative", scale: &Scale{Replicas: intp(-1)}, field: "scale.replicas"},
		{name: "perNode", scale: &Scale{PerNode: &zone}},
		{name: "perNode and replicas", scale: &Scale{Replicas: intp(2), PerNode: &zone}, field: "scale"},
		{name: "perNode invalid constraint", scale: &Scale{PerNode: &[]placement.Constraint{{Key: "zone", Operator: placement.OperatorExists, Values: []string{"a"}}}}, field: "scale.perNode"},
		{name: "minAvailable equals replicas", scale: &Scale{Replicas: intp(3), MinAvailable: 3}},
		{name: "minAvailable default replicas", scale: &Scale{MinAvailable: 1}},
		{name: "minAvailable above replicas", scale: &Scale{Replicas: intp(2), MinAvailable: 3}, field: "scale.minAvailable"},
		{name: "minAvailable above default replicas", scale: &Scale{MinAvailable: 2}, field: "scale.minAvailable"},
		{name: "minAvailable negative", scale: &Scale{MinAvailable: -1}, field: "scale.minAvailable"},
		{name: "minAvailable with perNode", scale: &Scale{PerNode: &zone, MinAvailable: 2}, field: "scale.minAvailable"},
		{name: "minAvailable 0 with perNode", scale: &Scale{PerNode: &zone}},
		{name: "perNode empty is every node", scale: &Scale{PerNode: &[]placement.Constraint{}}},
		{name: "stableIdentity", scale: &Scale{Replicas: intp(2), StableIdentity: true}},
		{name: "strategy ab-switch", ro: &RolloutSpec{Strategy: "ab-switch"}},
		{name: "strategy rolling", ro: &RolloutSpec{Strategy: "rolling"}},
		{name: "strategy unknown", ro: &RolloutSpec{Strategy: "canary"}, field: "rollout.strategy"},
		{name: "maxSurge negative", ro: &RolloutSpec{MaxSurge: intp(-1)}, field: "rollout.maxSurge"},
		{name: "maxUnavailable negative", ro: &RolloutSpec{MaxUnavailable: intp(-1)}, field: "rollout.maxUnavailable"},
		{name: "maxSurge 0 alone", ro: &RolloutSpec{MaxSurge: intp(0)}, field: "rollout"},
		{name: "both 0", ro: &RolloutSpec{Strategy: "rolling", MaxSurge: intp(0), MaxUnavailable: intp(0)}, field: "rollout"},
		{name: "maxSurge 0 maxUnavailable 1", ro: &RolloutSpec{MaxSurge: intp(0), MaxUnavailable: intp(1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := validManifest()
			m.Scale, m.Rollout = tc.scale, tc.ro
			err := m.Validate()
			if tc.field == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			var me *ManifestError
			if !errors.As(err, &me) {
				t.Fatalf("Validate = %v, want a ManifestError on %s", err, tc.field)
			}
			if me.Field != tc.field {
				t.Fatalf("field = %q, want %q (%v)", me.Field, tc.field, err)
			}
			wantErr(t, err, ErrInvalidManifest)
		})
	}
}

func TestManifest_InstanceName(t *testing.T) {
	m := validManifest()
	m.Name = "web"
	m.Namespace = ""
	if got, want := m.InstanceName(0), "web-0."+DefaultNamespace; got != want {
		t.Errorf("InstanceName(0) = %q, want %q", got, want)
	}
	m.Namespace = "shop"
	if got, want := m.InstanceName(12), "web-12.shop"; got != want {
		t.Errorf("InstanceName(12) = %q, want %q", got, want)
	}
}

func TestPlane_VerifyRefusesScaleNotYetServed(t *testing.T) {
	zone := []placement.Constraint{{Key: "zone", Operator: placement.OperatorIn, Values: []string{"a"}}}
	refused := []struct {
		name  string
		scale *Scale
		ro    *RolloutSpec
		field string
	}{
		{name: "replicas 2", scale: &Scale{Replicas: intp(2)}, field: "scale.replicas"},
		{name: "replicas 0", scale: &Scale{Replicas: intp(0)}, field: "scale.replicas"},
		{name: "perNode", scale: &Scale{PerNode: &zone}, field: "scale.perNode"},
		{name: "empty perNode", scale: &Scale{PerNode: &[]placement.Constraint{}}, field: "scale.perNode"},
		{name: "rolling", ro: &RolloutSpec{Strategy: "rolling"}, field: "rollout.strategy"},
		{name: "maxSurge 2", ro: &RolloutSpec{MaxSurge: intp(2)}, field: "rollout.maxSurge"},
		{name: "maxUnavailable 1", ro: &RolloutSpec{Strategy: "ab-switch", MaxUnavailable: intp(1)}, field: "rollout.maxUnavailable"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			m := validManifest()
			m.Scale, m.Rollout = tc.scale, tc.ro
			_, err := f.plane.Deploy(callertest.APIContext(), "acme", f.sign(t, m))
			wantErr(t, err, ErrInvalidManifest)
			var me *ManifestError
			if !errors.As(err, &me) || me.Field != tc.field {
				t.Fatalf("Deploy = %v, want a ManifestError on %s", err, tc.field)
			}
			if _, err := f.plane.Get(callertest.APIContext(), "acme", m.Name); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Get after a refused deploy = %v, want ErrNotFound", err)
			}
			if got := f.launcher.running(); len(got) != 0 {
				t.Fatalf("launched %v after a refused deploy", got)
			}

			// A redeploy of a deployed service is refused the same way.
			f.deploy(t, m.Name)
			_, err = f.plane.replace(callertest.APIContext(), "acme", f.sign(t, m))
			wantErr(t, err, ErrInvalidManifest)
			if !errors.As(err, &me) || me.Field != tc.field {
				t.Fatalf("replace = %v, want a ManifestError on %s", err, tc.field)
			}
		})
	}

	served := []struct {
		name  string
		scale *Scale
		ro    *RolloutSpec
	}{
		{name: "replicas 1", scale: &Scale{Replicas: intp(1)}},
		{name: "ab-switch", ro: &RolloutSpec{Strategy: "ab-switch"}},
		{name: "default bounds", ro: &RolloutSpec{Strategy: "ab-switch", MaxSurge: intp(1), MaxUnavailable: intp(0)}},
	}
	for _, tc := range served {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			m := validManifest()
			m.Scale, m.Rollout = tc.scale, tc.ro
			if _, err := f.plane.Deploy(callertest.APIContext(), "acme", f.sign(t, m)); err != nil {
				t.Fatalf("Deploy: %v", err)
			}
		})
	}
}
