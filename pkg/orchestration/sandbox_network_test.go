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

package orchestration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/recordlog"
)

// TestACPBackend_SandboxNetwork_DefaultsToIsolated is the regression guard for
// the audit finding: every sandboxed ACP session used to launch with
// --network host, which put the container in the host's network namespace and
// within reach of every loopback-bound service on the machine.
func TestACPBackend_SandboxNetwork_DefaultsToIsolated(t *testing.T) {
	spec := spawnSandboxSpec(t, ACPBackendConfig{Command: "opencode"})

	if spec.Network != container.SandboxNetworkBridge.String() {
		t.Fatalf("sandboxed session network = %q, want %q", spec.Network, container.SandboxNetworkBridge)
	}
	if !container.SandboxNetwork(spec.Network).IsolatesHost() {
		t.Fatalf("sandboxed session shares the host network namespace: %q", spec.Network)
	}
}

// TestACPBackend_SandboxNetwork_HostRequiresOperatorConfig proves the escape
// hatch exists and is reachable ONLY through backend configuration, and that
// taking it is announced in the log.
func TestACPBackend_SandboxNetwork_HostRequiresOperatorConfig(t *testing.T) {
	logger := recordlog.New()
	spec := spawnSandboxSpecWithLogger(t, ACPBackendConfig{
		Command:        "opencode",
		SandboxNetwork: container.SandboxNetworkHost,
	}, logger)

	if spec.Network != container.SandboxNetworkHost.String() {
		t.Fatalf("configured network = %q, want %q", spec.Network, container.SandboxNetworkHost)
	}
	if warn := logger.AtLevel("WARN"); !strings.Contains(warn, "host network namespace") {
		t.Errorf("expected a warning about host networking, got:\n%s", warn)
	}
}

// TestACPBackend_SandboxNetwork_CustomNetworkIsHonored covers the operator who
// puts agents on a dedicated user-defined network.
func TestACPBackend_SandboxNetwork_CustomNetworkIsHonored(t *testing.T) {
	spec := spawnSandboxSpec(t, ACPBackendConfig{
		Command:        "opencode",
		SandboxNetwork: container.SandboxNetwork("quicbaas-agents"),
	})

	if spec.Network != "quicbaas-agents" {
		t.Fatalf("network = %q, want quicbaas-agents", spec.Network)
	}
}

// TestACPBackend_SandboxNetwork_InvalidConfigFailsSafe proves a malformed
// configuration value falls back to the isolated default instead of reaching
// the runtime command line, and says so.
func TestACPBackend_SandboxNetwork_InvalidConfigFailsSafe(t *testing.T) {
	logger := recordlog.New()
	spec := spawnSandboxSpecWithLogger(t, ACPBackendConfig{
		Command:        "opencode",
		SandboxNetwork: container.SandboxNetwork("--privileged"),
	}, logger)

	if spec.Network != container.SandboxNetworkDefault.String() {
		t.Fatalf("network = %q, want the safe default %q", spec.Network, container.SandboxNetworkDefault)
	}
	if warn := logger.AtLevel("WARN"); !strings.Contains(warn, "invalid sandbox_network") {
		t.Errorf("expected an invalid-network warning, got:\n%s", warn)
	}
}

// TestACPBackend_SandboxNetwork_RequestCannotSelectHost proves the network is
// not caller-controlled: a SpawnRequest has no network field, so no combination
// of request values can move a session onto the host namespace.
func TestACPBackend_SandboxNetwork_RequestCannotSelectHost(t *testing.T) {
	runtime := &specCapturingContainerRuntime{t: t}
	backend := NewACPBackend(ACPBackendConfig{Command: "opencode"})
	backend.SetContainerRuntime(runtime)

	ctx, cancel := context.WithTimeout(ContextWithTenant(context.Background(), "system"), 2*time.Second)
	defer cancel()
	sess, err := backend.Spawn(ctx, &SpawnRequest{
		WorkDir:        "/tmp",
		SandboxMode:    sandboxpolicy.SandboxModeRequired,
		ContainerImage: "opencode:test",
		// Everything a caller can express about the container.
		Env:         map[string]string{"NETWORK": "host", "QUICBAAS_NETWORK": "host"},
		ExtraArgs:   []string{"--network", "host"},
		ExtraMounts: []container.ContainerMount{{Source: "/tmp", Target: "/mnt/tmp"}},
	})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	defer func() { _ = backend.Close(context.Background(), sess.ID) }()

	if !container.SandboxNetwork(runtime.gotSpec.Network).IsolatesHost() {
		t.Fatalf("a caller moved the session onto the host namespace: %q", runtime.gotSpec.Network)
	}
}

// spawnSandboxSpec spawns one sandboxed session against a capturing runtime and
// returns the ContainerSpec the backend built.
func spawnSandboxSpec(t *testing.T, cfg ACPBackendConfig) *container.ContainerSpec {
	t.Helper()
	return spawnSandboxSpecWithLogger(t, cfg, recordlog.New())
}

// spawnSandboxSpecWithLogger is spawnSandboxSpec with a caller-supplied logger
// so a test can assert on the advisories the spawn emitted.
func spawnSandboxSpecWithLogger(t *testing.T, cfg ACPBackendConfig, logger *recordlog.Logger) *container.ContainerSpec {
	t.Helper()

	runtime := &specCapturingContainerRuntime{t: t}
	backend := NewACPBackend(cfg)
	backend.SetContainerRuntime(runtime)
	backend.SetLogger(logger)

	ctx, cancel := context.WithTimeout(ContextWithTenant(context.Background(), "system"), 2*time.Second)
	defer cancel()

	sess, err := backend.Spawn(ctx, &SpawnRequest{
		WorkDir:        "/tmp",
		SandboxMode:    sandboxpolicy.SandboxModeRequired,
		ContainerImage: "opencode:test",
	})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	t.Cleanup(func() { _ = backend.Close(context.Background(), sess.ID) })

	if runtime.gotSpec == nil {
		t.Fatal("the runtime never received a ContainerSpec")
	}
	return runtime.gotSpec
}
