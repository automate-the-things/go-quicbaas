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
	"reflect"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// ErrSandboxProviderRegistration is what SandboxProviderRegistry.Register
// refuses with; the error that wraps it carries the reason.
var ErrSandboxProviderRegistration = errors.New("orchestration: sandbox provider not registered")

// SandboxProvider runs a unit of the `confidential-vm` isolation class, each
// unit in a confidential VM of its own. PlatformClass names the platform the
// provider runs on and does not change. A container that is gone answers
// ErrContainerNotFound from Stop, Remove, IsRunning and ExitCode. A provider
// that cannot give the unit its own confidential VM returns an error and
// starts nothing.
type SandboxProvider interface {
	// PlatformClass names the platform the provider's confidential VMs run
	// on. It answers the same value for the life of the provider.
	PlatformClass() string
	// Pull fetches the image, named by a reference pinned to its digest.
	Pull(ctx context.Context, image string) error
	// Run starts the container in a confidential VM of its own and answers
	// its ID. Whenever a container was created its ID is answered, with the
	// error if there is one; an empty ID with an error means nothing was
	// created.
	Run(ctx context.Context, spec *container.ContainerSpec) (string, error)
	// Stop stops the container, named by its ID or the name it was run with.
	Stop(ctx context.Context, containerID string) error
	// Remove removes the container, running or not, and its confidential VM.
	Remove(ctx context.Context, containerID string) error
	// IsRunning reports whether the container runs.
	IsRunning(ctx context.Context, containerID string) (bool, error)
	// ExitCode reports the container's exit code once it has exited, and
	// exited false while it has not.
	ExitCode(ctx context.Context, containerID string) (code int, exited bool, err error)
	// Exec runs a command in the running container, inside its confidential
	// VM, and answers its exit code. A command that ran and failed is no
	// error.
	Exec(ctx context.Context, containerID string, spec *container.ExecSpec) (*container.ExecResult, error)
}

// SandboxProviderRegistry holds the sandbox providers of a node, one for each
// platform class. The zero value is ready to use. It is safe for concurrent
// use, and must not be copied after first use.
type SandboxProviderRegistry struct {
	mu sync.RWMutex
	// providers maps a platform class to its provider. It is made on the
	// first Register.
	providers map[string]SandboxProvider
}

// Register adds p under its platform class. A nil registry, a nil provider
// (or a nil pointer, map, func, chan or slice held in p), an empty platform
// class and a class that already has a provider are refused with
// ErrSandboxProviderRegistration; the provider registered first is kept.
func (r *SandboxProviderRegistry) Register(p SandboxProvider) error {
	if r == nil {
		return fmt.Errorf("%w: the registry is nil", ErrSandboxProviderRegistration)
	}
	if p == nil {
		return fmt.Errorf("%w: the provider is nil", ErrSandboxProviderRegistration)
	}
	switch v := reflect.ValueOf(p); v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Func, reflect.Chan, reflect.Slice:
		if v.IsNil() {
			return fmt.Errorf("%w: the provider is a nil %T", ErrSandboxProviderRegistration, p)
		}
	}
	class := p.PlatformClass()
	if class == "" {
		return fmt.Errorf("%w: the provider names no platform class", ErrSandboxProviderRegistration)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, taken := r.providers[class]; taken {
		return fmt.Errorf("%w: platform class %q already has a provider", ErrSandboxProviderRegistration, class)
	}
	if r.providers == nil {
		r.providers = map[string]SandboxProvider{}
	}
	r.providers[class] = p
	return nil
}

// For answers the provider registered for exactly platformClass. A nil
// registry, an empty class and a class with no provider answer nil, false.
func (r *SandboxProviderRegistry) For(platformClass string) (SandboxProvider, bool) {
	if r == nil || platformClass == "" {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[platformClass]
	return p, ok
}
