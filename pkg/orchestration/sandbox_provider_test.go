// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// registryProvider is a SandboxProvider that only names its platform class.
type registryProvider struct {
	class string
}

func (p *registryProvider) PlatformClass() string { return p.class }

func (p *registryProvider) Pull(context.Context, string) error { return nil }

func (p *registryProvider) Run(context.Context, *container.ContainerSpec) (string, error) {
	return "id", nil
}

func (p *registryProvider) Stop(context.Context, string) error { return nil }

func (p *registryProvider) Remove(context.Context, string) error { return nil }

func (p *registryProvider) IsRunning(context.Context, string) (bool, error) { return true, nil }

func (p *registryProvider) ExitCode(context.Context, string) (int, bool, error) {
	return 0, false, nil
}

func (p *registryProvider) Exec(context.Context, string, *container.ExecSpec) (*container.ExecResult, error) {
	return &container.ExecResult{}, nil
}

// The provider types below can hold nil and still answer their methods, so
// only the check for nil refuses a nil value of one.
type (
	mapProvider   map[string]string
	funcProvider  func()
	chanProvider  chan struct{}
	sliceProvider []string
)

func (mapProvider) PlatformClass() string                                         { return "platform-map" }
func (mapProvider) Pull(context.Context, string) error                            { return nil }
func (mapProvider) Run(context.Context, *container.ContainerSpec) (string, error) { return "id", nil }
func (mapProvider) Stop(context.Context, string) error                            { return nil }
func (mapProvider) Remove(context.Context, string) error                          { return nil }
func (mapProvider) IsRunning(context.Context, string) (bool, error)               { return true, nil }
func (mapProvider) ExitCode(context.Context, string) (int, bool, error)           { return 0, false, nil }
func (mapProvider) Exec(context.Context, string, *container.ExecSpec) (*container.ExecResult, error) {
	return &container.ExecResult{}, nil
}

func (funcProvider) PlatformClass() string                                         { return "platform-func" }
func (funcProvider) Pull(context.Context, string) error                            { return nil }
func (funcProvider) Run(context.Context, *container.ContainerSpec) (string, error) { return "id", nil }
func (funcProvider) Stop(context.Context, string) error                            { return nil }
func (funcProvider) Remove(context.Context, string) error                          { return nil }
func (funcProvider) IsRunning(context.Context, string) (bool, error)               { return true, nil }
func (funcProvider) ExitCode(context.Context, string) (int, bool, error)           { return 0, false, nil }
func (funcProvider) Exec(context.Context, string, *container.ExecSpec) (*container.ExecResult, error) {
	return &container.ExecResult{}, nil
}

func (chanProvider) PlatformClass() string                                         { return "platform-chan" }
func (chanProvider) Pull(context.Context, string) error                            { return nil }
func (chanProvider) Run(context.Context, *container.ContainerSpec) (string, error) { return "id", nil }
func (chanProvider) Stop(context.Context, string) error                            { return nil }
func (chanProvider) Remove(context.Context, string) error                          { return nil }
func (chanProvider) IsRunning(context.Context, string) (bool, error)               { return true, nil }
func (chanProvider) ExitCode(context.Context, string) (int, bool, error)           { return 0, false, nil }
func (chanProvider) Exec(context.Context, string, *container.ExecSpec) (*container.ExecResult, error) {
	return &container.ExecResult{}, nil
}

func (sliceProvider) PlatformClass() string                                         { return "platform-slice" }
func (sliceProvider) Pull(context.Context, string) error                            { return nil }
func (sliceProvider) Run(context.Context, *container.ContainerSpec) (string, error) { return "id", nil }
func (sliceProvider) Stop(context.Context, string) error                            { return nil }
func (sliceProvider) Remove(context.Context, string) error                          { return nil }
func (sliceProvider) IsRunning(context.Context, string) (bool, error)               { return true, nil }
func (sliceProvider) ExitCode(context.Context, string) (int, bool, error)           { return 0, false, nil }
func (sliceProvider) Exec(context.Context, string, *container.ExecSpec) (*container.ExecResult, error) {
	return &container.ExecResult{}, nil
}

func TestSandboxProviderRegistry_RegisterAndFor(t *testing.T) {
	none := func(t *testing.T, r *SandboxProviderRegistry, class string) {
		t.Helper()
		if p, ok := r.For(class); p != nil || ok {
			t.Errorf("For(%q) = %v, %v, want nil, false", class, p, ok)
		}
	}
	refused := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrSandboxProviderRegistration) {
			t.Errorf("Register = %v, want ErrSandboxProviderRegistration", err)
		}
	}
	register := func(t *testing.T, r *SandboxProviderRegistry, p SandboxProvider) {
		t.Helper()
		if err := r.Register(p); err != nil {
			t.Fatalf("Register(%q): %v", p.PlatformClass(), err)
		}
	}

	t.Run("each class gives its own provider", func(t *testing.T) {
		var r SandboxProviderRegistry
		one, two := &registryProvider{class: "platform-one"}, &registryProvider{class: "platform-two"}
		register(t, &r, one)
		register(t, &r, two)
		for _, want := range []*registryProvider{one, two} {
			if got, ok := r.For(want.class); !ok || got != SandboxProvider(want) {
				t.Errorf("For(%q) = %v, %v, want its own provider", want.class, got, ok)
			}
		}
	})

	t.Run("no provider", func(t *testing.T) {
		var r SandboxProviderRegistry
		register(t, &r, &registryProvider{class: "platform-one"})
		for _, class := range []string{"platform-two", "", "Platform-One"} {
			none(t, &r, class)
		}
		none(t, &SandboxProviderRegistry{}, "platform-one")
		none(t, nil, "platform-one")
	})

	t.Run("refused registrations", func(t *testing.T) {
		var r SandboxProviderRegistry
		refused(t, r.Register(nil))
		refused(t, r.Register((*registryProvider)(nil)))
		refused(t, r.Register(&registryProvider{}))
		none(t, &r, "")
		var absent *SandboxProviderRegistry
		refused(t, absent.Register(&registryProvider{class: "platform-one"}))
	})

	t.Run("a provider that holds nil", func(t *testing.T) {
		for _, c := range []struct{ absent, present SandboxProvider }{
			{mapProvider(nil), mapProvider{}},
			{funcProvider(nil), funcProvider(func() {})},
			{chanProvider(nil), make(chanProvider)},
			{sliceProvider(nil), sliceProvider{}},
		} {
			t.Run(c.absent.PlatformClass(), func(t *testing.T) {
				var r SandboxProviderRegistry
				refused(t, r.Register(c.absent))
				none(t, &r, c.absent.PlatformClass())
				register(t, &r, c.present)
				if _, ok := r.For(c.present.PlatformClass()); !ok {
					t.Error("a provider that is not nil was not registered")
				}
			})
		}
	})

	t.Run("a second provider for a class", func(t *testing.T) {
		var r SandboxProviderRegistry
		first := &registryProvider{class: "platform-one"}
		register(t, &r, first)
		refused(t, r.Register(&registryProvider{class: "platform-one"}))
		if got, ok := r.For("platform-one"); !ok || got != SandboxProvider(first) {
			t.Errorf("For = %v, %v, want the first provider", got, ok)
		}
	})

	t.Run("concurrent use", func(t *testing.T) {
		var r SandboxProviderRegistry
		const n = 16
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			class := fmt.Sprintf("platform-%d", i)
			wg.Add(2)
			go func() {
				defer wg.Done()
				errs[i] = r.Register(&registryProvider{class: class})
			}()
			go func() {
				defer wg.Done()
				if p, ok := r.For(class); ok && p.PlatformClass() != class {
					t.Errorf("For(%q) gave the provider of %q", class, p.PlatformClass())
				}
			}()
		}
		wg.Wait()
		for i, err := range errs {
			class := fmt.Sprintf("platform-%d", i)
			if err != nil {
				t.Errorf("Register(%q): %v", class, err)
			}
			if p, ok := r.For(class); !ok || p.PlatformClass() != class {
				t.Errorf("For(%q) = %v, %v, want its provider", class, p, ok)
			}
		}
	})
}
