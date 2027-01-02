package serviceplane

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// errNoProvider marks noProviderLauncher's own refusal.
var errNoProvider = errors.New("the node has no provider")

// noProviderLauncher is the package's fake launcher on a node with no sandbox
// provider: it enforces the confidential-vm class by admitting no manifest of
// it. It reports exits too, so a plane that runs jobs takes it.
type noProviderLauncher struct{ *launcher }

func (l *noProviderLauncher) EnforcesIsolation(class IsolationClass) bool {
	return class == IsolationConfidentialVM
}

func (l *noProviderLauncher) AdmitManifest(m *Manifest) error {
	class, err := ResolveIsolationClass(m.IsolationClass)
	if err != nil {
		return err
	}
	if class == IsolationConfidentialVM {
		return fmt.Errorf("%w: %w", errNoProvider, ErrSandboxProvider)
	}
	return nil
}

func (l *noProviderLauncher) Wait(context.Context, *Service) (ExitStatus, error) {
	return ExitStatus{}, nil
}

// TestAdmission_NoSandboxProviderStoresNothing: a confidential-vm manifest the
// launcher has no provider for is refused with ErrSandboxProvider, not as an
// invalid manifest, before anything is stored, granted or launched.
func TestAdmission_NoSandboxProviderStoresNothing(t *testing.T) {
	newPlane := func(t *testing.T, jobs bool) *fixture {
		t.Helper()
		l := &noProviderLauncher{launcher: &launcher{}}
		f := newFixture(t, func(c *Config) {
			c.Launcher = l
			if jobs {
				c.Placer, c.Node, c.Scheduler = noPlacer{}, "n1", noScheduler{}
			}
		})
		f.launcher = l.launcher
		return f
	}
	// refused asserts err is the refusal, and that since the ledger was reset
	// and the launcher had made calls calls, nothing was granted or launched.
	refused := func(t *testing.T, f *fixture, err error, calls int) {
		t.Helper()
		wantErr(t, err, ErrSandboxProvider)
		wantErr(t, err, errNoProvider)
		if errors.Is(err, ErrInvalidManifest) {
			t.Errorf("error = %v, also matches ErrInvalidManifest", err)
		}
		if got := f.ledger.String(); got != "" {
			t.Errorf("a refused manifest granted: %s", got)
		}
		if got := f.launcher.calls; len(got) != calls {
			t.Errorf("a refused manifest reached the launcher: %v", got[calls:])
		}
	}

	for _, class := range []IsolationClass{IsolationConfidentialVM, "kata-qemu-tdx"} {
		t.Run("deploy "+string(class), func(t *testing.T) {
			f := newPlane(t, false)
			m := validManifest()
			m.IsolationClass = class
			_, err := f.plane.Deploy(callertest.APIContext(), "acme", f.sign(t, m))
			refused(t, f, err, 0)
			var se *ServiceError
			if !errors.As(err, &se) || se.Sentinel != ErrSandboxProvider {
				t.Errorf("error = %#v, want a ServiceError with sentinel ErrSandboxProvider", err)
			}
			if _, err := f.plane.Get(callertest.APIContext(), "acme", m.Name); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get after a refused deploy = %v, want ErrNotFound", err)
			}
		})
	}

	t.Run("release", func(t *testing.T) {
		f := newPlane(t, false)
		f.deploy(t, "web")
		f.ledger.reset()
		calls := len(f.launcher.calls)
		rel := fillRelease("2.0.0")
		rel.Manifest.IsolationClass = IsolationConfidentialVM
		refused(t, f, f.plane.AdmitRelease("acme", rel), calls)
		refused(t, f, f.plane.FillSlot(callertest.APIContext(), 1, "a", rel), calls)
		svc, err := f.plane.Get(callertest.APIContext(), "acme", "web")
		if err != nil {
			t.Fatal(err)
		}
		if len(svc.Slots) != 0 || svc.Slot != "" {
			t.Errorf("a refused fill wrote slots %v, active %q", svc.Slots, svc.Slot)
		}
		if svc.State != StateRunning || len(f.launcher.running()) != 1 {
			t.Errorf("after a refused fill the service is %s with instances %v, want it running", svc.State, f.launcher.running())
		}
	})

	t.Run("job", func(t *testing.T) {
		f := newPlane(t, true)
		j := validJob()
		j.IsolationClass = IsolationConfidentialVM
		sj, err := SignJob(j, "k1", f.key)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.plane.DeployJob(callertest.APIContext(), "acme", sj)
		refused(t, f, err, 0)
		if _, err := f.plane.GetJob(callertest.APIContext(), "acme", j.Name); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetJob after a refused deploy = %v, want ErrNotFound", err)
		}
	})
}
