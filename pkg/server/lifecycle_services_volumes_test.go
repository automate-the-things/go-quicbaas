package server

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

var serviceVolumeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

func TestServiceVolumeName_IsScopedByTenantServiceAndVolume(t *testing.T) {
	cases := []struct {
		name string
		a, b [3]string
	}{
		{name: "two tenants", a: [3]string{"acme", "web", "data"}, b: [3]string{"globex", "web", "data"}},
		{name: "two services of one tenant", a: [3]string{"acme", "web", "data"}, b: [3]string{"acme", "api", "data"}},
		{name: "two volumes of one service", a: [3]string{"acme", "web", "data"}, b: [3]string{"acme", "web", "logs"}},
		{name: "tenant/service boundary", a: [3]string{"ab", "c", "data"}, b: [3]string{"a", "bc", "data"}},
		{name: "service/volume boundary", a: [3]string{"acme", "ab", "c"}, b: [3]string{"acme", "a", "bc"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := serviceVolumeName(tc.a[0], tc.a[1], tc.a[2])
			y := serviceVolumeName(tc.b[0], tc.b[1], tc.b[2])
			if x == y {
				t.Fatalf("%v and %v share the claim name %q", tc.a, tc.b, x)
			}
			for _, n := range []string{x, y} {
				if !serviceVolumeNamePattern.MatchString(n) || len(n) != 38 {
					t.Fatalf("claim name %q (%d characters) is not a valid volume name", n, len(n))
				}
			}
		})
	}
}

// volumeTestService is a launchable service of acme/web in slot that
// declares the data volume.
func volumeTestService(tenant, name, slot string) *serviceplane.Service {
	m := serviceplane.Manifest{}
	m.Volumes = []serviceplane.Volume{{Name: "data", MountPath: "/var/lib/web", SizeBytes: 1 << 20}}
	svc := identityTestService(m)
	svc.Tenant, svc.Name, svc.Slot = tenant, name, slot
	svc.Manifest.Tenant, svc.Manifest.Name = tenant, name
	return svc
}

// Two slots, and two launches, of one service claim the same volume.
func TestContainerLauncher_VolumeClaimIsStableAcrossSlotsAndLaunches(t *testing.T) {
	fake := &fakeServiceContainers{}
	l := testLauncher(t, fake)
	for _, slot := range []string{"a", "b", "a"} {
		if err := l.Launch(context.Background(), volumeTestService("acme", "web", slot)); err != nil {
			t.Fatalf("Launch slot %s: %v", slot, err)
		}
	}
	want := serviceVolumeName("acme", "web", "data")
	for i, run := range fake.runs {
		if len(run.Volumes) != 1 || run.Volumes[0].Name != want || run.Volumes[0].Target != "/var/lib/web" {
			t.Fatalf("launch %d claims %+v, want %s at /var/lib/web", i, run.Volumes, want)
		}
	}
}

// A manifest that names no tenant or no service cannot scope its volume and
// is refused before the engine is touched.
func TestContainerLauncher_RefusesAnUnscopedVolume(t *testing.T) {
	for _, tc := range []struct{ name, tenant, svc string }{
		{name: "no tenant", svc: "web"},
		{name: "no service name", tenant: "acme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeServiceContainers{}
			l := testLauncher(t, fake)
			svc := volumeTestService("acme", "web", "a")
			svc.Manifest.Tenant, svc.Manifest.Name = tc.tenant, tc.svc
			if err := l.Launch(context.Background(), svc); !errors.Is(err, errServiceUnenforceable) {
				t.Fatalf("Launch = %v, want errServiceUnenforceable", err)
			}
			if len(fake.pulled) != 0 || len(fake.runs) != 0 || len(fake.removed) != 0 {
				t.Fatalf("the engine was touched: pulled %v runs %d removed %v", fake.pulled, len(fake.runs), fake.removed)
			}
		})
	}
}
