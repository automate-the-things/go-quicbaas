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

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// fakePlacementClient records the placement verbs; the embedded nil
// OrchestratorClient panics if a command reaches past them.
type fakePlacementClient struct {
	OrchestratorClient
	declared  *orchestratorSDK.DeclareFleetPlacementSpecRequest
	named     []string
	tenant    string
	closed    bool
	withdrawn bool
	moves     *orchestratorSDK.ListFleetPlacementActuationsRequest
}

func (f *fakePlacementClient) ListFleetPlacementActuations(_ context.Context, req *orchestratorSDK.ListFleetPlacementActuationsRequest) (*orchestratorSDK.ListFleetPlacementActuationsResponse, error) {
	f.moves = req
	return &orchestratorSDK.ListFleetPlacementActuationsResponse{Actuations: []*orchestratorSDK.FleetPlacementActuation{}}, nil
}

func (f *fakePlacementClient) Close() error { f.closed = true; return nil }

func (f *fakePlacementClient) DeclareFleetPlacementSpec(_ context.Context, req *orchestratorSDK.DeclareFleetPlacementSpecRequest) (*orchestratorSDK.FleetPlacementSpec, error) {
	f.declared, f.tenant = req, req.TenantID
	out := *req.Spec
	out.Generation++
	return &out, nil
}

func (f *fakePlacementClient) GetFleetPlacementSpec(_ context.Context, req *orchestratorSDK.FleetPlacementSpecRequest) (*orchestratorSDK.FleetPlacementSpec, error) {
	f.named = append(f.named, req.Name)
	return &orchestratorSDK.FleetPlacementSpec{Name: req.Name, Role: "agent", Hosts: []string{"h1"}, Generation: 1}, nil
}

func (f *fakePlacementClient) ListFleetPlacementSpecs(_ context.Context, req *orchestratorSDK.ListFleetPlacementSpecsRequest) (*orchestratorSDK.ListFleetPlacementSpecsResponse, error) {
	f.tenant = req.TenantID
	return &orchestratorSDK.ListFleetPlacementSpecsResponse{Specs: []*orchestratorSDK.FleetPlacementSpec{{Name: "agents"}}, Count: 1}, nil
}

func (f *fakePlacementClient) WithdrawFleetPlacementSpec(_ context.Context, req *orchestratorSDK.FleetPlacementSpecRequest) (*orchestratorSDK.WithdrawFleetPlacementSpecResponse, error) {
	f.named, f.withdrawn = append(f.named, req.Name), true
	return &orchestratorSDK.WithdrawFleetPlacementSpecResponse{Name: req.Name, Withdrawn: true}, nil
}

func (f *fakePlacementClient) GetFleetPlacementDrift(_ context.Context, req *orchestratorSDK.FleetPlacementSpecRequest) (*orchestratorSDK.FleetPlacementDrift, error) {
	f.named = append(f.named, req.Name)
	return &orchestratorSDK.FleetPlacementDrift{Spec: req.Name, ObservedWork: 1}, nil
}

func withFakePlacement(t *testing.T, fake OrchestratorClient) {
	t.Helper()
	origFactory, origTimeout, origTenant, origFmt := orchestratorClientFactory, globalTimeout, globalTenantID, fleetOutputFmt
	orchestratorClientFactory = func() (OrchestratorClient, error) { return fake, nil }
	globalTimeout, globalTenantID, fleetOutputFmt = 5*time.Second, "acme", "json"
	t.Cleanup(func() {
		orchestratorClientFactory, globalTimeout, globalTenantID, fleetOutputFmt = origFactory, origTimeout, origTenant, origFmt
	})
}

// runPlacement runs `fleet placement <args>` on a fresh command tree, so no
// flag value leaks between cases.
func runPlacement(t *testing.T, args ...string) error {
	t.Helper()
	placementRole, placementHosts, placementHostCount, placementCapabilities = "", nil, 0, nil
	placementActuate, placementGeneration, placementFile = false, 0, ""
	actuationSpec, actuationWork, actuationOutcome = "", "", ""
	cmd := newFleetPlacementCommand()
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return cmd.Execute()
}

func TestFleetPlacementCommands(t *testing.T) {
	fake := &fakePlacementClient{}
	withFakePlacement(t, fake)

	if err := runPlacement(t, "declare", "ci", "--role", "ci", "--host-count", "2", "--capability", "gpu", "--generation", "3"); err != nil {
		t.Fatalf("declare: %v", err)
	}
	spec := fake.declared.Spec
	if fake.tenant != "acme" || spec.Name != "ci" || spec.Role != "ci" || spec.HostCount != 2 ||
		len(spec.RequiredCapabilities) != 1 || spec.RequiredCapabilities[0] != "gpu" || spec.Generation != 3 || len(spec.Hosts) != 0 {
		t.Fatalf("declared %+v for tenant %q", spec, fake.tenant)
	}
	if !fake.closed {
		t.Fatal("the client was not closed")
	}

	for _, verb := range []string{"get", "drift", "withdraw"} {
		if err := runPlacement(t, verb, "agents"); err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
	}
	if strings.Join(fake.named, ",") != "agents,agents,agents" || !fake.withdrawn {
		t.Fatalf("named %v, withdrawn %v", fake.named, fake.withdrawn)
	}
	fake.tenant = ""
	if err := runPlacement(t, "list"); err != nil || fake.tenant != "acme" {
		t.Fatalf("list: %v, tenant %q", err, fake.tenant)
	}
	if err := runPlacement(t, "get"); err == nil {
		t.Fatal("get with no name: want a usage error")
	}
	if err := runPlacement(t, "actuations", "--spec", "agents", "--work", "s1", "--outcome", "failed"); err != nil {
		t.Fatalf("actuations: %v", err)
	}
	if m := fake.moves; m.TenantID != "acme" || m.SpecName != "agents" || m.WorkID != "s1" || m.Outcome != "failed" {
		t.Fatalf("actuations asked for %+v", m)
	}
}

// --file gives the spec and the flags the caller set override it.
func TestFleetPlacementDeclareFromFile(t *testing.T) {
	fake := &fakePlacementClient{}
	withFakePlacement(t, fake)
	path := filepath.Join(t.TempDir(), "agents.yaml")
	if err := os.WriteFile(path, []byte("role: agent\nhosts: [h1, h2]\nrequired_capabilities: [gpu]\ngeneration: 4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runPlacement(t, "declare", "agents", "--file", path, "--hosts", "h3"); err != nil {
		t.Fatalf("declare --file: %v", err)
	}
	spec := fake.declared.Spec
	if spec.Name != "agents" || spec.Role != "agent" || strings.Join(spec.Hosts, ",") != "h3" ||
		spec.RequiredCapabilities[0] != "gpu" || spec.Generation != 4 {
		t.Fatalf("declared %+v", spec)
	}

	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(other, []byte(`{"name":"other","role":"agent"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runPlacement(t, "declare", "agents", "--file", other); err == nil {
		t.Fatal("a file naming another spec: want an error")
	}
	if err := runPlacement(t, "declare", "agents", "--file", filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("an absent file: want an error")
	}
}

// A spec printed as YAML uses the json field names, so declaring it back
// from the file keeps every field.
func TestFleetPlacementYAMLRoundTrip(t *testing.T) {
	roundTrip := func(t *testing.T, spec *orchestratorSDK.FleetPlacementSpec) *orchestratorSDK.FleetPlacementSpec {
		t.Helper()
		var out bytes.Buffer
		if err := formatFleetPlacement(spec, "yaml", &out); err != nil {
			t.Fatalf("formatFleetPlacement: %v", err)
		}
		text := out.String()
		if strings.Contains(text, "requiredcapabilities") || strings.Contains(text, "hostcount") {
			t.Fatalf("YAML uses Go field names:\n%s", text)
		}
		path := filepath.Join(t.TempDir(), "spec.yaml")
		if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		fake := &fakePlacementClient{}
		withFakePlacement(t, fake)
		if err := runPlacement(t, "declare", spec.Name, "--file", path); err != nil {
			t.Fatalf("declare --file of the printed spec: %v", err)
		}
		return fake.declared.Spec
	}

	var out bytes.Buffer
	listed := &orchestratorSDK.FleetPlacementSpec{Name: "agents", Role: "agent", Hosts: []string{"h1"}, RequiredCapabilities: []string{"gpu"}, Actuate: true, Generation: 7}
	if err := formatFleetPlacement(listed, "yaml", &out); err != nil {
		t.Fatalf("formatFleetPlacement: %v", err)
	}
	if !strings.Contains(out.String(), "required_capabilities:") {
		t.Fatalf("YAML lacks required_capabilities:\n%s", out.String())
	}
	got := roundTrip(t, listed)
	if strings.Join(got.Hosts, ",") != "h1" || strings.Join(got.RequiredCapabilities, ",") != "gpu" || !got.Actuate || got.Generation != 7 {
		t.Fatalf("declared %+v, want the printed spec", got)
	}

	counted := roundTrip(t, &orchestratorSDK.FleetPlacementSpec{Name: "pool", Role: "agent", HostCount: 3})
	if counted.HostCount != 3 {
		t.Fatalf("declared %+v, want host_count 3", counted)
	}
}

// A client without the placement verbs is refused, not a panic.
func TestFleetPlacementClientWithoutVerbs(t *testing.T) {
	withFakePlacement(t, &closeOnlyClient{})
	if err := runPlacement(t, "list"); err == nil {
		t.Fatal("want an error from a client with no placement verbs")
	}
}

type closeOnlyClient struct{ OrchestratorClient }

func (closeOnlyClient) Close() error { return nil }

func TestFormatFleetPlacementTable(t *testing.T) {
	cases := []struct {
		v    interface{}
		want []string
	}{
		{&orchestratorSDK.FleetPlacementSpec{Name: "ci", Role: "ci", HostCount: 2, Generation: 3}, []string{"NAME", "ci", "2 hosts", "3"}},
		{&orchestratorSDK.ListFleetPlacementSpecsResponse{Specs: []*orchestratorSDK.FleetPlacementSpec{{Name: "agents", Hosts: []string{"h1", "h2"}}}}, []string{"agents", "h1,h2"}},
		{&orchestratorSDK.WithdrawFleetPlacementSpecResponse{Name: "agents", Withdrawn: true}, []string{"Withdrawn:", "agents"}},
		{&orchestratorSDK.FleetPlacementDrift{Spec: "agents", Role: "agent", ObservedWork: 1, AdmissibleHosts: []string{"h1"},
			Findings: []orchestratorSDK.FleetPlacementFinding{{Kind: "host_not_admitted", Host: "h2", WorkID: "s1",
				Remedy: orchestratorSDK.FleetPlacementRemedy{Action: "move", Destinations: []string{"h1"}}}}},
			[]string{"Observed work:", "host_not_admitted", "s1", "move"}},
		{&orchestratorSDK.ListFleetPlacementActuationsResponse{Actuations: []*orchestratorSDK.FleetPlacementActuation{{
			SpecName: "agents", WorkID: "s1", SourceHost: "h2", Outcome: "custody_unavailable",
			RecordedAt: time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)}}},
			[]string{"OUTCOME", "2026-11-14T00:00:00Z", "h2", "custody_unavailable"}},
	}
	for _, tc := range cases {
		var out bytes.Buffer
		if err := formatFleetPlacement(tc.v, "table", &out); err != nil {
			t.Fatalf("%T: %v", tc.v, err)
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%T table lacks %q:\n%s", tc.v, want, out.String())
			}
		}
	}
	var out bytes.Buffer
	if err := formatFleetPlacement(&orchestratorSDK.FleetPlacementSpec{Name: "ci"}, "json", &out); err != nil ||
		!strings.Contains(out.String(), `"name": "ci"`) {
		t.Fatalf("json = %q, %v", out.String(), err)
	}
	if err := formatFleetPlacement(42, "table", &out); err == nil {
		t.Fatal("an unknown result: want an error")
	}
}
