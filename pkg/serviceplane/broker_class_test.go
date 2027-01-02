package serviceplane

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

func launcherCalls(f *fixture) []string {
	f.launcher.mu.Lock()
	defer f.launcher.mu.Unlock()
	return slices.Clone(f.launcher.calls)
}

func TestPlane_RefusesBrokerClassOutsideTheBrokerTenants(t *testing.T) {
	ctx := callertest.APIContext()

	for name, brokers := range map[string][]string{
		"no broker tenants": nil,
		"another tenant":    {"platform"},
	} {
		t.Run("deploy/"+name, func(t *testing.T) {
			f := newFixture(t, func(c *Config) { c.BrokerTenants = brokers })
			m := validManifest()
			m.Class = ClassBroker
			_, err := f.plane.Deploy(ctx, "acme", f.sign(t, m))
			wantErr(t, err, ErrBrokerClass)
			if got := f.ledger.String(); got != "" {
				t.Fatalf("ledger = %q, want nothing granted", got)
			}
			if calls := launcherCalls(f); len(calls) != 0 {
				t.Fatalf("launcher calls = %v, want none", calls)
			}
			_, err = f.plane.Get(ctx, "acme", "web")
			wantErr(t, err, ErrNotFound)
		})
	}

	t.Run("redeploy", func(t *testing.T) {
		f := newFixture(t, func(c *Config) { c.BrokerTenants = []string{"platform"} })
		before := f.deploy(t, "web")
		ledger := f.ledger.String()
		calls := launcherCalls(f)

		m := validManifest()
		m.Class = ClassBroker
		_, err := f.plane.replace(ctx, "acme", f.sign(t, m))
		wantErr(t, err, ErrBrokerClass)

		svc, err := f.plane.Get(ctx, "acme", "web")
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if svc.Revision != before.Revision || svc.Manifest.Class != before.Manifest.Class {
			t.Fatalf("stored revision %d class %q, want %d %q",
				svc.Revision, svc.Manifest.Class, before.Revision, before.Manifest.Class)
		}
		if got := f.ledger.String(); got != ledger {
			t.Fatalf("ledger = %q, want %q", got, ledger)
		}
		if got := launcherCalls(f); !slices.Equal(got, calls) {
			t.Fatalf("launcher calls = %v, want %v", got, calls)
		}
	})

	t.Run("an empty broker tenant is a config error", func(t *testing.T) {
		f := newFixture(t)
		cfg := Config{Store: f.plane.store, Verifier: f.plane.verifier, Launcher: f.launcher, BrokerTenants: []string{""}}
		for _, g := range f.grants {
			cfg.Grants = append(cfg.Grants, g)
		}
		_, err := NewPlane(cfg)
		wantErr(t, err, ErrConfig)
	})
}

func TestPlane_BrokerTenantDeploysABrokerClassService(t *testing.T) {
	ctx := callertest.APIContext()
	f := newFixture(t, func(c *Config) { c.BrokerTenants = []string{"acme"} })
	m := validManifest()
	m.Class = ClassBroker

	svc, err := f.plane.Deploy(ctx, "acme", f.sign(t, m))
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if svc.Manifest.Class != ClassBroker || svc.State != StateRunning {
		t.Fatalf("service class %q state %q, want broker running", svc.Manifest.Class, svc.State)
	}
	if calls := launcherCalls(f); len(calls) == 0 {
		t.Fatal("broker-class service never launched")
	}
	for _, k := range GrantKinds {
		if !strings.Contains(f.ledger.String(), string(k)) {
			t.Fatalf("ledger %q lacks the %s grant", f.ledger.String(), k)
		}
	}
}

func TestManifest_ClassDefaultsToStandard(t *testing.T) {
	for _, c := range []Class{"", ClassStandard, ClassBroker} {
		m := validManifest()
		m.Class = c
		if err := m.Validate(); err != nil {
			t.Fatalf("class %q: %v", c, err)
		}
	}
	b, err := json.Marshal(validManifest())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"class"`) {
		t.Fatalf("an unset class is marshalled: %s", b)
	}
}
