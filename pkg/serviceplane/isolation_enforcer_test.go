// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package serviceplane

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// exitLauncher is the package's fake launcher that reports exits, so a plane
// that runs jobs takes it. It says nothing of any isolation class.
type exitLauncher struct{ *launcher }

func (exitLauncher) Wait(context.Context, *Service) (ExitStatus, error) { return ExitStatus{}, nil }

// enforcingLauncher is an exitLauncher with the IsolationEnforcer
// capability: it enforces the classes listed.
type enforcingLauncher struct {
	exitLauncher
	classes []IsolationClass
}

func (l *enforcingLauncher) EnforcesIsolation(class IsolationClass) bool {
	return slices.Contains(l.classes, class)
}

// Every launch of the plane passes the isolation class check: launchEnforced
// alone names the launcher's Launch, called or taken as a value.
func TestLauncherLaunch_OnlyInLaunchEnforced(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var in []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, decl := range parsed.Decls {
			name := file
			if fn, ok := decl.(*ast.FuncDecl); ok {
				name = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				launch, ok := n.(*ast.SelectorExpr)
				if !ok || launch.Sel.Name != "Launch" {
					return true
				}
				if field, ok := launch.X.(*ast.SelectorExpr); ok && field.Sel.Name == "launcher" {
					in = append(in, name)
				}
				return true
			})
		}
	}
	if !slices.Equal(in, []string{"launchEnforced"}) {
		t.Fatalf("launcher.Launch is used in %v, want launchEnforced alone, once", in)
	}
}

// filingScheduler is a JobScheduler that names the jobs filed on it.
type filingScheduler struct {
	JobScheduler
	filed []string
}

func (s *filingScheduler) ScheduleJob(_ context.Context, job *scheduler.Job) error {
	s.filed = append(s.filed, job.Name)
	job.ID = uint64(len(s.filed))
	return nil
}

// isolationRig is a fixture and the scheduler its plane files jobs on.
type isolationRig struct {
	*fixture
	scheduler *filingScheduler
}

// isolationFixture is a fixture whose plane runs jobs and launches through
// wrap's launcher over the fixture's fake one.
func isolationFixture(t *testing.T, wrap func(*launcher) Launcher) *isolationRig {
	t.Helper()
	fake, sched := &launcher{}, &filingScheduler{}
	f := newFixture(t, func(c *Config) {
		c.Launcher, c.Placer, c.Node, c.Scheduler = wrap(fake), noPlacer{}, "n1", sched
	})
	f.launcher = fake
	return &isolationRig{fixture: f, scheduler: sched}
}

// signJob signs validJob naming class.
func (f *fixture) signJob(t *testing.T, class IsolationClass) *SignedJob {
	t.Helper()
	j := validJob()
	j.IsolationClass = class
	sj, err := SignJob(j, "k1", f.key)
	if err != nil {
		t.Fatal(err)
	}
	return sj
}

// TestAdmission_LauncherThatDoesNotEnforceTheClass: the plane itself refuses
// a confidential-vm unit when its launcher does not declare it enforces the
// class, also when that launcher admits the manifest, and before anything is
// stored, granted or launched. The same launchers run node units.
func TestAdmission_LauncherThatDoesNotEnforceTheClass(t *testing.T) {
	for name, wrap := range map[string]func(*launcher) Launcher{
		"no support":            func(l *launcher) Launcher { return exitLauncher{l} },
		"only ManifestAdmitter": func(l *launcher) Launcher { return &admittingLauncher{launcher: l} },
		"declares no class":     func(l *launcher) Launcher { return &enforcingLauncher{exitLauncher: exitLauncher{l}} },
	} {
		// refused asserts err is the plane's refusal, and that nothing was
		// granted or launched since the ledger was reset and the launcher
		// had made calls calls.
		refused := func(t *testing.T, f *isolationRig, err error, calls int) {
			t.Helper()
			wantErr(t, err, ErrSandboxProvider)
			if errors.Is(err, ErrInvalidManifest) {
				t.Errorf("error = %v, also matches ErrInvalidManifest", err)
			}
			if got := f.ledger.String(); got != "" {
				t.Errorf("a refused manifest granted: %s", got)
			}
			if got := f.launcher.calls; len(got) != calls {
				t.Errorf("a refused manifest reached the launcher: %v", got[calls:])
			}
			if got := f.scheduler.filed; len(got) != 0 {
				t.Errorf("a refused manifest filed scheduler jobs: %v", got)
			}
		}
		for _, class := range []IsolationClass{IsolationConfidentialVM, "kata-qemu-snp", "kata-qemu-tdx"} {
			t.Run(name+"/deploy "+string(class), func(t *testing.T) {
				f := isolationFixture(t, wrap)
				m := validManifest()
				m.IsolationClass = class
				_, err := f.plane.Deploy(callertest.APIContext(), "acme", f.sign(t, m))
				refused(t, f, err, 0)
				if _, err := f.plane.Get(callertest.APIContext(), "acme", m.Name); !errors.Is(err, ErrNotFound) {
					t.Errorf("Get after a refused deploy = %v, want ErrNotFound", err)
				}
			})
			t.Run(name+"/release "+string(class), func(t *testing.T) {
				f := isolationFixture(t, wrap)
				f.deploy(t, "web")
				f.ledger.reset()
				calls := len(f.launcher.calls)
				rel := fillRelease("2.0.0")
				rel.Manifest.IsolationClass = class
				refused(t, f, f.plane.AdmitRelease("acme", rel), calls)
				refused(t, f, f.plane.FillSlot(callertest.APIContext(), 1, "a", rel), calls)
				svc, err := f.plane.Get(callertest.APIContext(), "acme", "web")
				if err != nil {
					t.Fatal(err)
				}
				if len(svc.Slots) != 0 || svc.Slot != "" || svc.Epoch != 0 || svc.State != StateRunning {
					t.Errorf("a refused fill left slots %v, active %q, epoch %d, state %s", svc.Slots, svc.Slot, svc.Epoch, svc.State)
				}
			})
			t.Run(name+"/job "+string(class), func(t *testing.T) {
				f := isolationFixture(t, wrap)
				_, err := f.plane.DeployJob(callertest.APIContext(), "acme", f.signJob(t, class))
				refused(t, f, err, 0)
				if _, err := f.plane.GetJob(callertest.APIContext(), "acme", "nightly"); !errors.Is(err, ErrNotFound) {
					t.Errorf("GetJob after a refused deploy = %v, want ErrNotFound", err)
				}
			})
		}
		for _, class := range []IsolationClass{"", IsolationNode} {
			t.Run(name+"/node units run, class "+string(class), func(t *testing.T) {
				runsClass(t, isolationFixture(t, wrap), class)
			})
		}
	}
}

// runsClass asserts f's plane deploys a service of class, fills a slot with a
// release of it, and deploys a job of it.
func runsClass(t *testing.T, f *isolationRig, class IsolationClass) {
	t.Helper()
	m := validManifest()
	m.IsolationClass = class
	if _, err := f.plane.Deploy(callertest.APIContext(), "acme", f.sign(t, m)); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	rel := fillRelease("2.0.0")
	rel.Manifest.IsolationClass = class
	if err := f.plane.AdmitRelease("acme", rel); err != nil {
		t.Fatalf("AdmitRelease: %v", err)
	}
	if err := f.plane.FillSlot(callertest.APIContext(), 1, "a", rel); err != nil {
		t.Fatalf("FillSlot: %v", err)
	}
	if got, want := f.launcher.running(), []string{"web@", "web@a"}; !slices.Equal(got, want) {
		t.Errorf("running %v, want %v", got, want)
	}
	if _, err := f.plane.DeployJob(callertest.APIContext(), "acme", f.signJob(t, class)); err != nil {
		t.Fatalf("DeployJob: %v", err)
	}
	if got := f.scheduler.filed; len(got) != 1 {
		t.Errorf("the deployed job filed scheduler jobs %v, want one", got)
	}
}

// TestAdmission_LauncherThatEnforcesTheClass: a launcher that declares the
// class is given its units, an alias asks for the class it resolves to, and a
// class that does not resolve is an invalid manifest.
func TestAdmission_LauncherThatEnforcesTheClass(t *testing.T) {
	wrap := func(l *launcher) Launcher {
		return &enforcingLauncher{exitLauncher: exitLauncher{l}, classes: []IsolationClass{IsolationConfidentialVM}}
	}
	for _, class := range []IsolationClass{IsolationConfidentialVM, "kata-qemu-snp", "kata-qemu-tdx", IsolationNode} {
		t.Run(string(class), func(t *testing.T) { runsClass(t, isolationFixture(t, wrap), class) })
	}
	t.Run("a class that does not resolve", func(t *testing.T) {
		rel := fillRelease("2.0.0")
		rel.Manifest.IsolationClass = "vm"
		err := isolationFixture(t, wrap).plane.AdmitRelease("acme", rel)
		wantErr(t, err, ErrInvalidManifest)
		wantIsolationError(t, err)
	})
}

// TestLaunch_StoredUnitOfAClassNoLongerEnforced: a confidential-vm unit whose
// record is already stored is not launched by a plane whose launcher does not
// enforce the class.
func TestLaunch_StoredUnitOfAClassNoLongerEnforced(t *testing.T) {
	stored := func(t *testing.T) (*isolationRig, *enforcingLauncher) {
		t.Helper()
		var l *enforcingLauncher
		f := isolationFixture(t, func(fake *launcher) Launcher {
			l = &enforcingLauncher{exitLauncher: exitLauncher{fake}, classes: []IsolationClass{IsolationConfidentialVM}}
			return l
		})
		m := validManifest()
		m.IsolationClass = IsolationConfidentialVM
		if _, err := f.plane.Deploy(callertest.APIContext(), "acme", f.sign(t, m)); err != nil {
			t.Fatal(err)
		}
		return f, l
	}
	// halted asserts the service is halted with no instance, and that only
	// its first launch reached the launcher.
	halted := func(t *testing.T, f *isolationRig, launches int) {
		t.Helper()
		svc, err := f.plane.Get(callertest.APIContext(), "acme", "web")
		if err != nil {
			t.Fatal(err)
		}
		if svc.State != StateHalted {
			t.Errorf("state = %s, want %s", svc.State, StateHalted)
		}
		got := 0
		for _, c := range f.launcher.calls {
			if strings.HasPrefix(c, "launch ") {
				got++
			}
		}
		if got != launches {
			t.Errorf("the launcher made %d launches (%v), want %d", got, f.launcher.calls, launches)
		}
	}

	t.Run("restart", func(t *testing.T) {
		f, l := stored(t)
		l.classes = nil
		_, err := f.plane.Restart(callertest.APIContext(), "acme", "web")
		wantErr(t, err, ErrSandboxProvider)
		halted(t, f, 1)
	})
	t.Run("start", func(t *testing.T) {
		f, l := stored(t)
		if _, err := f.plane.Stop(callertest.APIContext(), "acme", "web"); err != nil {
			t.Fatal(err)
		}
		l.classes = nil
		_, err := f.plane.Start(callertest.APIContext(), "acme", "web")
		wantErr(t, err, ErrSandboxProvider)
		halted(t, f, 1)
	})
	t.Run("relaunch after a failed switch", func(t *testing.T) {
		f, l := stored(t)
		rel := fillRelease("2.0.0")
		rel.Manifest.Role = "user"
		if err := f.plane.FillSlot(callertest.APIContext(), 1, "a", rel); err != nil {
			t.Fatal(err)
		}
		l.classes = nil
		f.grants[GrantRBAC].failRole = "user"
		err := f.plane.SwitchSlot(callertest.APIContext(), 1, "acme", "web", "a")
		wantErr(t, err, ErrGrant)
		wantErr(t, err, ErrSandboxProvider)
		halted(t, f, 2)
	})
}

// TestManifestDomain_HasOneDefinition: the domain of a manifest signature is
// written once under this package's directory, so no copy can drift from the
// one the verifier uses.
func TestManifestDomain_HasOneDefinition(t *testing.T) {
	domain := strings.TrimSpace(ManifestDomain)
	var found []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".go" {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for range strings.Count(string(src), domain) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(found, []string{"manifest.go"}) {
		t.Errorf("%q is written in %v, want manifest.go alone", domain, found)
	}
}
