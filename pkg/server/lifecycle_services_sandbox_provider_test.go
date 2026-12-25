package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

// testPlatform is a made-up platform class.
const testPlatform = "test-platform"

// containerProvider is a sandbox provider that runs a unit of one main
// container.
type containerProvider struct {
	*fakeServiceContainers
	class string
}

func (p *containerProvider) PlatformClass() string { return p.class }

// unitProvider is a sandbox provider that has sandboxes too, so it runs a
// unit of any number of containers.
type unitProvider struct {
	*sandboxEngine
	class string
}

func (p *unitProvider) PlatformClass() string { return p.class }

var (
	_ orchestration.SandboxProvider = (*containerProvider)(nil)
	_ orchestration.SandboxProvider = (*unitProvider)(nil)
	_ serviceSandboxes              = (*unitProvider)(nil)

	_ serviceplane.IsolationEnforcer = (*containerLauncher)(nil)
)

func newContainerProvider(class string) *containerProvider {
	return &containerProvider{fakeServiceContainers: &fakeServiceContainers{}, class: class}
}

func providerRegistry(t *testing.T, providers ...orchestration.SandboxProvider) *orchestration.SandboxProviderRegistry {
	t.Helper()
	r := &orchestration.SandboxProviderRegistry{}
	for _, p := range providers {
		if err := r.Register(p); err != nil {
			t.Fatalf("Register(%q): %v", p.PlatformClass(), err)
		}
	}
	return r
}

// providerLauncher is testLauncher over the node's engine with a registry and
// the node's platform class set, as attestation will set it.
func providerLauncher(t *testing.T, node serviceContainers, r *orchestration.SandboxProviderRegistry, class string) *containerLauncher {
	t.Helper()
	l := testLauncher(t, node)
	l.providers = r
	l.platformClass = func() (string, error) { return class, nil }
	return l
}

// assertUntouched checks that the engine saw no call at all.
func assertUntouched(t *testing.T, what string, f *fakeServiceContainers) {
	t.Helper()
	if len(f.pulled)+len(f.runs)+len(f.stopped)+len(f.removed)+len(f.inspected) != 0 {
		t.Errorf("%s was called: pulled %v, %d runs, stopped %v, removed %v, inspected %v",
			what, f.pulled, len(f.runs), f.stopped, f.removed, f.inspected)
	}
}

// launcherCall is one of the launcher's calls that reach an engine.
type launcherCall struct {
	name string
	do   func(*serviceplane.Service) error
}

// launcherCalls are the five calls that ask owner for an engine. Running
// fails the test when it answers true with an error.
func launcherCalls(t *testing.T, l *containerLauncher) []launcherCall {
	ctx := context.Background()
	return []launcherCall{
		{"Launch", func(svc *serviceplane.Service) error { return l.Launch(ctx, svc) }},
		{"Running", func(svc *serviceplane.Service) error {
			running, err := l.Running(ctx, svc)
			if err != nil && running {
				t.Errorf("Running = true with error %v", err)
			}
			return err
		}},
		{"Wait", func(svc *serviceplane.Service) error {
			_, err := l.Wait(ctx, svc)
			return err
		}},
		{"Refresh", func(svc *serviceplane.Service) error { return l.Refresh(ctx, svc) }},
		{"Halt", func(svc *serviceplane.Service) error { return l.Halt(ctx, svc) }},
	}
}

// A confidential-vm unit runs, is inspected and is halted through the sandbox
// provider of the node's platform class, and never on the node's engine.
func TestContainerLauncher_ConfidentialVMRunsThroughProvider(t *testing.T) {
	ctx := context.Background()
	for _, class := range []serviceplane.IsolationClass{serviceplane.IsolationConfidentialVM, "kata-qemu-snp", "kata-qemu-tdx"} {
		t.Run(string(class), func(t *testing.T) {
			node, provider, other := &fakeServiceContainers{}, newContainerProvider(testPlatform), newContainerProvider("other-platform")
			registry := providerRegistry(t, other, provider)
			l := providerLauncher(t, node, registry, testPlatform)
			svc := standaloneUnit()
			svc.Manifest.IsolationClass = class
			name := serviceInstanceName(svc)

			if err := l.AdmitManifest(&svc.Manifest); err != nil {
				t.Fatalf("AdmitManifest: %v", err)
			}
			assertUntouched(t, "the provider, by admission,", provider.fakeServiceContainers)
			if err := l.Launch(ctx, svc); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if !slices.Equal(provider.pulled, []string{"registry.example/web@sha256:web"}) || len(provider.runs) != 1 || provider.runs[0].Name != name {
				t.Fatalf("the provider pulled %v and ran %v, want the unit's one container", provider.pulled, provider.runs)
			}
			if running, err := l.Running(ctx, svc); err != nil || !running {
				t.Fatalf("Running = %v, %v, want true", running, err)
			}
			provider.exited, provider.exitCode = true, 3
			if status, err := l.Wait(ctx, svc); err != nil || !status.Exited || status.Code != 3 {
				t.Fatalf("Wait = %+v, %v, want exited with 3", status, err)
			}
			if !slices.Equal(provider.inspected, []string{name, name}) {
				t.Fatalf("the provider inspected %v, want the container for Running and for Wait", provider.inspected)
			}
			if err := l.Refresh(ctx, svc); err != nil {
				t.Fatalf("Refresh: %v", err)
			}
			provider.removed = nil
			if err := l.Halt(ctx, svc); err != nil {
				t.Fatalf("Halt: %v", err)
			}
			if !slices.Equal(provider.stopped, []string{name}) || !slices.Equal(provider.removed, []string{name}) {
				t.Fatalf("the provider stopped %v and removed %v, want %s", provider.stopped, provider.removed, name)
			}

			// A launcher built over the same registry, as after a restart,
			// reaches the same provider for the recorded service.
			provider.exited, provider.inspected, provider.stopped, provider.removed = false, nil, nil, nil
			recorded := *svc
			restarted := providerLauncher(t, node, registry, testPlatform)
			if running, err := restarted.Running(ctx, &recorded); err != nil || !running {
				t.Fatalf("Running after a restart = %v, %v, want true", running, err)
			}
			if err := restarted.Halt(ctx, &recorded); err != nil {
				t.Fatalf("Halt after a restart: %v", err)
			}
			if !slices.Equal(provider.inspected, []string{name}) || !slices.Equal(provider.stopped, []string{name}) || !slices.Equal(provider.removed, []string{name}) {
				t.Fatalf("after a restart the provider inspected %v, stopped %v, removed %v, want %s each",
					provider.inspected, provider.stopped, provider.removed, name)
			}
			assertUntouched(t, "the node engine", node)
			assertUntouched(t, "the other platform's provider", other.fakeServiceContainers)
		})
	}

	t.Run("a unit in the provider's sandbox", func(t *testing.T) {
		node, svc := &fakeServiceContainers{}, fullUnit()
		svc.Manifest.IsolationClass = serviceplane.IsolationConfidentialVM
		provider := &unitProvider{sandboxEngine: newSandboxEngine(svc), class: testPlatform}
		l := providerLauncher(t, node, providerRegistry(t, provider), testPlatform)
		if err := l.Launch(ctx, svc); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if want := []string{"migrate", "seed", "proxy", "web"}; !slices.Equal(provider.started(), want) {
			t.Fatalf("the provider started %v, want %v", provider.started(), want)
		}
		for name, sandbox := range provider.joined {
			if sandbox != "sb-1" {
				t.Errorf("%s joined sandbox %q, want the provider's sb-1", name, sandbox)
			}
		}
		provider.events = nil
		if err := l.Halt(ctx, svc); err != nil {
			t.Fatalf("Halt: %v", err)
		}
		if provider.index("remove-sandbox sandbox") < 0 {
			t.Fatalf("Halt left the provider's sandbox; events %v", provider.events)
		}
		assertUntouched(t, "the node engine", node)
	})
}

// An alias is not a platform requirement, as serviceplane documents: on a node
// of either platform, a unit of either alias runs on that node's provider. A
// change that binds an alias to its platform changes this test and those docs.
func TestContainerLauncher_AliasDoesNotRequireItsPlatform(t *testing.T) {
	const snp, tdx = "test-snp", "test-tdx"
	for _, platform := range []string{snp, tdx} {
		for _, alias := range []serviceplane.IsolationClass{"kata-qemu-snp", "kata-qemu-tdx"} {
			t.Run(string(alias)+" on "+platform, func(t *testing.T) {
				node := &fakeServiceContainers{}
				providers := map[string]*containerProvider{snp: newContainerProvider(snp), tdx: newContainerProvider(tdx)}
				l := providerLauncher(t, node, providerRegistry(t, providers[snp], providers[tdx]), platform)
				svc := standaloneUnit()
				svc.Manifest.IsolationClass = alias
				if err := l.Launch(context.Background(), svc); err != nil {
					t.Fatalf("Launch: %v", err)
				}
				for class, p := range providers {
					want := 0
					if class == platform {
						want = 1
					}
					if len(p.runs) != want {
						t.Errorf("the %s provider ran %d containers, want %d", class, len(p.runs), want)
					}
				}
				assertUntouched(t, "the node engine", node)
			})
		}
	}
}

// A confidential-vm unit the node has no provider for is refused by every
// call, on no engine: nothing falls back to the node's, and nothing is
// answered as already gone.
func TestContainerLauncher_ConfidentialVMWithoutProviderRefuses(t *testing.T) {
	errAttest := errors.New("no attestation result")
	answers := func(class string, err error) func() (string, error) {
		return func() (string, error) { return class, err }
	}
	for _, tc := range []struct {
		name string
		// registered is the platform class of a registered provider; empty
		// registers none. noRegistry leaves the launcher without a registry.
		registered    string
		noRegistry    bool
		platformClass func() (string, error)
		cause         error
	}{
		{name: "no registry", noRegistry: true, platformClass: answers(testPlatform, nil)},
		{name: "empty registry", platformClass: answers(testPlatform, nil)},
		{name: "provider of another platform", registered: "other-platform", platformClass: answers(testPlatform, nil)},
		{name: "no platform class source", registered: testPlatform},
		{name: "empty platform class", registered: testPlatform, platformClass: answers("", nil)},
		{name: "platform class fails", registered: testPlatform, platformClass: answers(testPlatform, errAttest), cause: errAttest},
	} {
		for _, class := range []serviceplane.IsolationClass{serviceplane.IsolationConfidentialVM, "kata-qemu-snp"} {
			t.Run(tc.name+"/"+string(class), func(t *testing.T) {
				node, provider := &fakeServiceContainers{}, newContainerProvider(tc.registered)
				l := testLauncher(t, node)
				l.platformClass = tc.platformClass
				switch {
				case tc.noRegistry:
				case tc.registered == "":
					l.providers = providerRegistry(t)
				default:
					l.providers = providerRegistry(t, provider)
				}
				refused := func(call string, err error) {
					t.Helper()
					if !errors.Is(err, serviceplane.ErrSandboxProvider) {
						t.Errorf("%s = %v, want ErrSandboxProvider", call, err)
					}
					if tc.cause != nil && !errors.Is(err, tc.cause) {
						t.Errorf("%s = %v, want it to carry %v", call, err, tc.cause)
					}
				}
				for _, call := range launcherCalls(t, l) {
					svc := standaloneUnit()
					svc.Manifest.IsolationClass = class
					refused(call.name, call.do(svc))

					// A refused service that is not placed stays so.
					unplaced := standaloneUnit()
					unplaced.Manifest.IsolationClass = class
					unplaced.Node = ""
					if err := call.do(unplaced); err == nil || unplaced.Node != "" {
						t.Errorf("%s of an unplaced unit = %v and recorded node %q, want a refusal and no node", call.name, err, unplaced.Node)
					}

					// The owning node is checked first: recovery leaves a
					// service another node owns alone on that error.
					remote := standaloneUnit()
					remote.Manifest.IsolationClass = class
					remote.Node = "node-b"
					if err := call.do(remote); !errors.Is(err, serviceplane.ErrNodeUnreachable) || errors.Is(err, serviceplane.ErrSandboxProvider) {
						t.Errorf("%s of node-b's unit = %v, want ErrNodeUnreachable alone", call.name, err)
					}
				}
				m := standaloneUnit().Manifest
				m.IsolationClass = class
				refused("AdmitManifest", l.AdmitManifest(&m))
				assertUntouched(t, "the node engine", node)
				assertUntouched(t, "the provider", provider.fakeServiceContainers)
			})
		}
	}
}

// A node unit runs on the node's engine whatever providers are registered,
// and a class that does not resolve runs nowhere.
func TestContainerLauncher_NodeClassNeverReachesProvider(t *testing.T) {
	newLauncher := func(t *testing.T) (*containerLauncher, *fakeServiceContainers, *containerProvider) {
		t.Helper()
		node, provider := &fakeServiceContainers{}, newContainerProvider(testPlatform)
		l := providerLauncher(t, node, providerRegistry(t, provider), testPlatform)
		l.platformClass = func() (string, error) {
			t.Error("the platform class was read for a unit that is not confidential-vm")
			return testPlatform, nil
		}
		return l, node, provider
	}

	for _, class := range []serviceplane.IsolationClass{"", serviceplane.IsolationNode} {
		t.Run("class "+string(class), func(t *testing.T) {
			l, node, provider := newLauncher(t)
			svc := standaloneUnit()
			svc.Manifest.IsolationClass = class
			if err := l.AdmitManifest(&svc.Manifest); err != nil {
				t.Errorf("AdmitManifest: %v", err)
			}
			for _, call := range launcherCalls(t, l) {
				if err := call.do(svc); err != nil {
					t.Errorf("%s: %v", call.name, err)
				}
			}
			name := serviceInstanceName(svc)
			if len(node.pulled) != 1 || len(node.runs) != 1 || !slices.Equal(node.inspected, []string{name, name}) || !slices.Equal(node.stopped, []string{name}) {
				t.Errorf("the node engine pulled %v, ran %d, inspected %v, stopped %v; want every call",
					node.pulled, len(node.runs), node.inspected, node.stopped)
			}
			assertUntouched(t, "the provider", provider.fakeServiceContainers)
		})
	}

	t.Run("a class that does not resolve", func(t *testing.T) {
		l, node, provider := newLauncher(t)
		svc := standaloneUnit()
		svc.Manifest.IsolationClass = "vm"
		refused := func(call string, err error) {
			t.Helper()
			var me *serviceplane.ManifestError
			if !errors.As(err, &me) || me.Field != "isolationClass" {
				t.Errorf("%s = %v, want a ManifestError on isolationClass", call, err)
			}
		}
		for _, call := range launcherCalls(t, l) {
			refused(call.name, call.do(svc))
		}
		refused("AdmitManifest", l.AdmitManifest(&svc.Manifest))
		assertUntouched(t, "the node engine", node)
		assertUntouched(t, "the provider", provider.fakeServiceContainers)
	})
}

// The launcher declares the confidential-vm class alone, so a plane over it
// admits such a unit exactly when the node has its provider, and records and
// launches nothing for it otherwise.
func TestContainerLauncher_PlaneAdmitsConfidentialVM(t *testing.T) {
	ctx := servicesAPICtx()
	for _, class := range []serviceplane.IsolationClass{"", serviceplane.IsolationNode, "kata-qemu-snp", "vm"} {
		if (&containerLauncher{}).EnforcesIsolation(class) {
			t.Errorf("EnforcesIsolation(%q) = true, want the resolved confidential-vm class alone", class)
		}
	}
	for _, registered := range []bool{true, false} {
		t.Run(fmt.Sprintf("provider registered %t", registered), func(t *testing.T) {
			node, provider := &fakeServiceContainers{}, newContainerProvider(testPlatform)
			registry := providerRegistry(t)
			if registered {
				registry = providerRegistry(t, provider)
			}
			rt := serviceplanetest.NewRuntime(t)
			plane := rt.PlaneOn(t, providerLauncher(t, node, registry, testPlatform))
			_, err := plane.Deploy(ctx, "acme", rt.SignIsolationClass(t, "acme", "web", "kata-qemu-snp"))
			assertUntouched(t, "the node engine", node)
			if registered {
				if err != nil || len(provider.runs) != 1 {
					t.Fatalf("Deploy = %v with %d runs on the provider, want one", err, len(provider.runs))
				}
				return
			}
			if !errors.Is(err, serviceplane.ErrSandboxProvider) {
				t.Fatalf("Deploy = %v, want ErrSandboxProvider", err)
			}
			if _, err := plane.Get(ctx, "acme", "web"); !errors.Is(err, serviceplane.ErrNotFound) {
				t.Fatalf("Get after a refused deploy = %v, want ErrNotFound", err)
			}
		})
	}
}

// The node's own launcher holds the composer's registry. The composition
// gives it no platform class, so a confidential-vm manifest is refused even
// with a provider registered.
func TestComposedServicePlaneRuntime_SandboxProviders(t *testing.T) {
	node := useFakeServiceContainers(t)
	srv := grantsTestServer(t)
	provider := newContainerProvider(testPlatform)
	registry := providerRegistry(t, provider)
	srv.opts.servicePlane = &service.ServicePlaneRuntime{
		Verifier:         serviceplane.Keyring{"k1": manifestPublicKey(t)},
		SandboxProviders: registry,
	}
	rt, err := srv.composedServicePlaneRuntime()
	if err != nil || rt == nil {
		t.Fatalf("got %v, %v; want a runtime", rt, err)
	}
	l, ok := rt.Launcher.(*containerLauncher)
	if !ok {
		t.Fatalf("launcher = %#v, want the node's container launcher", rt.Launcher)
	}
	if l.providers != registry {
		t.Fatalf("the launcher holds registry %p, want the composer's %p", l.providers, registry)
	}
	m := standaloneUnit().Manifest
	m.IsolationClass = serviceplane.IsolationConfidentialVM
	if err := l.AdmitManifest(&m); !errors.Is(err, serviceplane.ErrSandboxProvider) {
		t.Fatalf("AdmitManifest = %v, want ErrSandboxProvider", err)
	}
	assertUntouched(t, "the node engine", node)
	assertUntouched(t, "the provider", provider.fakeServiceContainers)
}
