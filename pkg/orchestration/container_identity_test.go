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
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// testContainerIdentity is the identity the sandboxSpec unit tests launch
// with. The label tests below use their own.
var testContainerIdentity = containerIdentity{SessionID: "ses-test", JobID: "job-test", TenantID: "tenant-test"}

// TestContainerIdentity_LabelsNameTheSessionJobTenantAndOwner: the labels are
// what maps a container back to its session; a placeholder maps it to nothing.
func TestContainerIdentity_LabelsNameTheSessionJobTenantAndOwner(t *testing.T) {
	labels := containerIdentity{SessionID: "ses-1", JobID: "job-1", TenantID: "acme"}.labels("claude", "/work")
	want := map[string]string{
		container.ContainerAgentLabel:   "claude",
		container.ContainerSessionLabel: "ses-1",
		container.ContainerJobLabel:     "job-1",
		container.ContainerTenantLabel:  "acme",
		container.ContainerOwnerLabel:   "/work",
	}
	for k, v := range want {
		if labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, labels[k], v)
		}
	}
	bare := containerIdentity{SessionID: "ses-2"}.labels("claude", "")
	for _, k := range []string{container.ContainerJobLabel, container.ContainerTenantLabel, container.ContainerOwnerLabel} {
		if _, ok := bare[k]; ok {
			t.Errorf("an unset %s was stamped anyway", k)
		}
	}
}

// TestNewContainerIdentity_DecidesTheIDBeforeTheLaunch: a resume keeps its ID,
// a fresh spawn gets one, and the job falls back to the turn attribution.
func TestNewContainerIdentity_DecidesTheIDBeforeTheLaunch(t *testing.T) {
	ctx := ContextWithTenant(t.Context(), "acme")
	resumed, err := newContainerIdentity(ctx, &SpawnRequest{JobID: "job-req"}, "ses-original")
	if err != nil {
		t.Fatalf("newContainerIdentity: %v", err)
	}
	if resumed.SessionID != "ses-original" || resumed.JobID != "job-req" || resumed.TenantID != "acme" {
		t.Fatalf("resumed identity = %+v", resumed)
	}

	attributed := WithTurnAttribution(ctx, TurnAttribution{JobID: "job-ctx"})
	fresh, err := newContainerIdentity(attributed, &SpawnRequest{}, "")
	if err != nil {
		t.Fatalf("newContainerIdentity: %v", err)
	}
	if !strings.HasPrefix(fresh.SessionID, "ses-") || fresh.JobID != "job-ctx" {
		t.Fatalf("fresh identity = %+v, want a generated ID and the attributed job", fresh)
	}
}

// TestSandboxSpec_StampsTheOwnerLabelOnEverySandboxContainer: the sweep can
// only be exact if the launch is labelled, and the label has to be on the SPEC
// rather than added at launch — ContainerConfigDigest measures spec.Labels, so
// a label the runtime injected below the measurement would make an attested
// container disagree with the configuration that was attested.
func TestSandboxSpec_StampsTheOwnerLabelOnEverySandboxContainer(t *testing.T) {
	backend := NewACPBackend(ACPBackendConfig{Command: "claude", CLIMode: true})
	backend.SetSandboxOwner("  /var/lib/quicbaas-agent  ")

	spec, err := backend.sandboxSpec(&SpawnRequest{WorkDir: WorkDirCurrent}, testContainerIdentity, "worker:1", []string{"claude"})
	if err != nil {
		t.Fatalf("sandboxSpec: %v", err)
	}
	if got := spec.Labels[container.ContainerOwnerLabel]; got != "/var/lib/quicbaas-agent" {
		t.Fatalf("owner label = %q, want the trimmed work directory", got)
	}
	if spec.Labels["quicbaas.agent"] == "" {
		t.Error("the owner label displaced the agent label")
	}

	digest, digestErr := container.ContainerConfigDigest(spec)
	if digestErr != nil {
		t.Fatalf("ContainerConfigDigest: %v", digestErr)
	}
	if digest == "" {
		t.Fatal("the labelled spec does not measure")
	}
}

// TestSandboxSpec_AnUnownedBackendStampsNoOwnerLabel is the bad-input twin: a
// backend nothing told which daemon it serves must leave the label off, so no
// sweep can ever claim its containers. An unswept container is an operator's
// problem; a container the wrong process sweeps is a running worker killed
// under someone else.
func TestSandboxSpec_AnUnownedBackendStampsNoOwnerLabel(t *testing.T) {
	backend := NewACPBackend(ACPBackendConfig{Command: "claude", CLIMode: true})

	spec, err := backend.sandboxSpec(&SpawnRequest{WorkDir: WorkDirCurrent}, testContainerIdentity, "worker:1", []string{"claude"})
	if err != nil {
		t.Fatalf("sandboxSpec: %v", err)
	}
	if _, ok := spec.Labels[container.ContainerOwnerLabel]; ok {
		t.Fatalf("an unowned backend stamped %q", spec.Labels[container.ContainerOwnerLabel])
	}
}
