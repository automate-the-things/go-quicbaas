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

package orchestration_test

import (
	"context"
	"errors"
	"testing"

	pkgorch "github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	sdkorch "github.com/jeremyhahn/go-quicbaas/sdk/go/orchestration"
)

// sdkSandboxProvider is a sandbox provider written only with SDK names.
type sdkSandboxProvider struct{ class string }

var _ sdkorch.SandboxProvider = (*sdkSandboxProvider)(nil)

func (p *sdkSandboxProvider) PlatformClass() string { return p.class }

func (*sdkSandboxProvider) Pull(context.Context, string) error { return nil }

func (*sdkSandboxProvider) Run(_ context.Context, spec *sdkorch.ContainerSpec) (string, error) {
	return spec.Name, nil
}

func (*sdkSandboxProvider) Stop(context.Context, string) error {
	return sdkorch.ErrContainerNotFound
}

func (*sdkSandboxProvider) Remove(context.Context, string) error {
	return sdkorch.ErrContainerNotFound
}

func (*sdkSandboxProvider) IsRunning(context.Context, string) (bool, error) {
	return false, sdkorch.ErrContainerNotFound
}

func (*sdkSandboxProvider) ExitCode(context.Context, string) (int, bool, error) {
	return 0, false, sdkorch.ErrContainerNotFound
}

func (*sdkSandboxProvider) Exec(context.Context, string, *sdkorch.ExecSpec) (*sdkorch.ExecResult, error) {
	return nil, sdkorch.ErrContainerNotFound
}

// TestSandboxProvider_IsTheHostType proves a provider written against the SDK
// plugs into the host's registry with no conversion.
func TestSandboxProvider_IsTheHostType(t *testing.T) {
	var host pkgorch.SandboxProviderRegistry
	var viaSDK *sdkorch.SandboxProviderRegistry = &host

	provider := &sdkSandboxProvider{class: "test-platform"}
	if err := viaSDK.Register(provider); err != nil {
		t.Fatalf("Register: %v", err)
	}
	got, ok := host.For("test-platform")
	if !ok || got != pkgorch.SandboxProvider(provider) {
		t.Fatalf("For on the host registry = %v, %v, want the SDK provider", got, ok)
	}

	err := viaSDK.Register(provider)
	if !errors.Is(err, sdkorch.ErrSandboxProviderRegistration) {
		t.Errorf("second Register = %v, want the SDK sentinel", err)
	}
	if !errors.Is(err, pkgorch.ErrSandboxProviderRegistration) {
		t.Errorf("second Register = %v, want the host sentinel", err)
	}
}
