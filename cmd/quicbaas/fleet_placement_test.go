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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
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

	consentListed   *orchestratorSDK.ListFleetPlacementConsentsRequest
	consentAnswered *orchestratorSDK.AnswerFleetPlacementConsentRequest
	consentCalls    int

	actuationsListed *orchestratorSDK.ListFleetPlacementActuationsRequest
}

func (f *fakePlacementClient) ListFleetPlacementActuations(_ context.Context, req *orchestratorSDK.ListFleetPlacementActuationsRequest) (*orchestratorSDK.ListFleetPlacementActuationsResponse, error) {
	f.actuationsListed = req
	return &orchestratorSDK.ListFleetPlacementActuationsResponse{Actuations: []*orchestratorSDK.FleetPlacementActuation{{ID: "a1", Outcome: "relocated"}}, Count: 1}, nil
}

func (f *fakePlacementClient) ListFleetPlacementConsents(_ context.Context, req *orchestratorSDK.ListFleetPlacementConsentsRequest) (*orchestratorSDK.ListFleetPlacementConsentsResponse, error) {
	f.consentListed, f.consentCalls = req, f.consentCalls+1
	return &orchestratorSDK.ListFleetPlacementConsentsResponse{Requests: []*orchestratorSDK.FleetPlacementConsentRequest{{ID: "c1", State: "pending"}}, Count: 1}, nil
}

func (f *fakePlacementClient) AnswerFleetPlacementConsent(_ context.Context, req *orchestratorSDK.AnswerFleetPlacementConsentRequest) (*orchestratorSDK.FleetPlacementConsentRequest, error) {
	f.consentAnswered, f.consentCalls = req, f.consentCalls+1
	return &orchestratorSDK.FleetPlacementConsentRequest{ID: req.ID, TenantID: req.TenantID, State: req.State, Reason: req.Reason}, nil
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
	placementConsentState, placementConsentGrant, placementConsentRefuse, placementConsentReason = "", false, false, ""
	placementActuationsPage = pageFlags{}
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
}

// actuateHelpStore is a placement store holding one spec.
type actuateHelpStore struct {
	orchestration.PlacementStore
	spec *orchestration.PlacementSpec
}

func (s actuateHelpStore) GetPlacement(context.Context, string, string) (*orchestration.PlacementSpec, error) {
	return s.spec, nil
}

// actuateHelpFleet is a fleet with no hosts and no work.
type actuateHelpFleet struct{}

func (actuateHelpFleet) PlacementHosts(context.Context, string) ([]orchestration.PlacementHost, error) {
	return nil, nil
}

func (actuateHelpFleet) PlacementWork(context.Context, string, string) ([]orchestration.PlacementWork, error) {
	return nil, nil
}

// TestFleetPlacementHelp_Actuate holds the help of --actuate to what the field
// does: the drift report gives a spec without it the disposition forbidden,
// and one with it the disposition of its role.
func TestFleetPlacementHelp_Actuate(t *testing.T) {
	disposition := func(actuate bool) string {
		spec := &orchestration.PlacementSpec{TenantID: "t1", Name: "agents", Role: "agent", Actuate: actuate}
		reporter, err := orchestration.NewDriftReporter(actuateHelpStore{spec: spec}, actuateHelpFleet{}, actuateHelpFleet{})
		require.NoError(t, err)
		report, err := reporter.ReportDrift(context.Background(), "t1", "agents")
		require.NoError(t, err)
		return string(report.Disposition)
	}
	assert.Equal(t, "forbidden", disposition(false))
	assert.Equal(t, "needs_consent", disposition(true))

	declare, _, err := newFleetPlacementCommand().Find([]string{"declare"})
	require.NoError(t, err)
	flag := declare.Flags().Lookup("actuate")
	require.NotNil(t, flag, "flag --actuate must be registered")
	assert.NotContains(t, flag.Usage, "until it exists")
	assert.Contains(t, flag.Usage, "instead of forbidden")
	assert.Contains(t, flag.Usage, "The server does not run the actuator, so no work moves")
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

// specOnlyPlacementClient has the five spec verbs and not the consent verbs.
type specOnlyPlacementClient struct {
	OrchestratorClient
	fleetPlacementClient
}

func TestFleetPlacementConsentCommands(t *testing.T) {
	fake := &fakePlacementClient{}
	withFakePlacement(t, fake)

	if err := runPlacement(t, "consent", "list"); err != nil {
		t.Fatalf("consent list: %v", err)
	}
	if got := fake.consentListed; got == nil || got.TenantID != "acme" || got.State != "" {
		t.Fatalf("consent list sent %+v", got)
	}
	if err := runPlacement(t, "consent", "list", "--state", "pending"); err != nil {
		t.Fatalf("consent list --state: %v", err)
	}
	if got := fake.consentListed; got.TenantID != "acme" || got.State != "pending" {
		t.Fatalf("consent list --state pending sent %+v", got)
	}

	if err := runPlacement(t, "consent", "answer", "c1", "--grant", "--reason", "r"); err != nil {
		t.Fatalf("consent answer --grant: %v", err)
	}
	if got := fake.consentAnswered; got == nil || got.TenantID != "acme" || got.ID != "c1" || got.State != "granted" || got.Reason != "r" {
		t.Fatalf("consent answer --grant sent %+v", got)
	}
	if err := runPlacement(t, "consent", "answer", "c2", "--refuse"); err != nil {
		t.Fatalf("consent answer --refuse: %v", err)
	}
	if got := fake.consentAnswered; got.ID != "c2" || got.State != "refused" || got.Reason != "" {
		t.Fatalf("consent answer --refuse sent %+v", got)
	}

	calls := fake.consentCalls
	for _, args := range [][]string{
		{"consent", "answer", "c3", "--grant", "--refuse"},
		{"consent", "answer", "c3"},
		{"consent", "answer", "--grant"},
	} {
		if err := runPlacement(t, args...); err == nil {
			t.Fatalf("%v: want a usage error", args)
		}
	}
	if fake.consentCalls != calls {
		t.Fatalf("a refused answer reached the client (%d calls, want %d)", fake.consentCalls, calls)
	}

	withFakePlacement(t, &specOnlyPlacementClient{OrchestratorClient: fake, fleetPlacementClient: fake})
	for _, args := range [][]string{{"consent", "list"}, {"consent", "answer", "c1", "--grant"}} {
		err := runPlacement(t, args...)
		if err == nil || !strings.Contains(err.Error(), "consent") {
			t.Fatalf("%v on a client without the consent verbs: %v, want a configuration error", args, err)
		}
	}
	if fake.consentCalls != calls {
		t.Fatal("a client without the consent verbs was called")
	}
}

func TestFleetPlacementActuationsCommand(t *testing.T) {
	fake := &fakePlacementClient{}
	withFakePlacement(t, fake)

	if err := runPlacement(t, "actuations"); err != nil {
		t.Fatalf("actuations: %v", err)
	}
	if got := fake.actuationsListed; got == nil || got.TenantID != "acme" || got.Spec != "" {
		t.Fatalf("actuations sent %+v", got)
	}
	if err := runPlacement(t, "actuations", "agents"); err != nil {
		t.Fatalf("actuations agents: %v", err)
	}
	if got := fake.actuationsListed; got.TenantID != "acme" || got.Spec != "agents" {
		t.Fatalf("actuations agents sent %+v", got)
	}
	if err := runPlacement(t, "actuations", "a", "b"); err == nil {
		t.Fatal("actuations with two specs: want a usage error")
	}
	if got := fake.actuationsListed.Params; got != (page.Params{}) {
		t.Fatalf("actuations with no paging flags sent %+v, want the server's default page", got)
	}
	if err := runPlacement(t, "actuations", "agents", "--limit", "5", "--offset", "10", "--sort", "ordered_at:desc", "--search", "s1"); err != nil {
		t.Fatalf("actuations with paging flags: %v", err)
	}
	if got := fake.actuationsListed; got.Spec != "agents" ||
		got.Params != (page.Params{Limit: 5, Offset: 10, Sort: "ordered_at:desc", Query: "s1"}) {
		t.Fatalf("actuations with paging flags sent %+v", got)
	}
	fake.actuationsListed = nil
	if err := runPlacement(t, "actuations", "--limit", "-1"); err == nil || fake.actuationsListed != nil {
		t.Fatalf("actuations --limit -1 = %v (sent %+v), want a refusal before any call", err, fake.actuationsListed)
	}

	fake.actuationsListed = nil
	withFakePlacement(t, &specOnlyPlacementClient{OrchestratorClient: fake, fleetPlacementClient: fake})
	if err := runPlacement(t, "actuations"); err == nil || !strings.Contains(err.Error(), "actuation") {
		t.Fatalf("actuations on a client without the verb: %v, want a configuration error", err)
	}
	if fake.actuationsListed != nil {
		t.Fatal("a client without the actuation verb was called")
	}
}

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
		{&orchestratorSDK.ListFleetPlacementConsentsResponse{Requests: []*orchestratorSDK.FleetPlacementConsentRequest{{ID: "c1", State: "granted", By: "alice",
			Move: orchestratorSDK.FleetPlacementConsentMove{SpecName: "agents", SpecGeneration: 4, Class: "agent", WorkID: "s1", SourceHost: "h2"}}}, Count: 1},
			[]string{"ID", "STATE", "SOURCE HOST", "BY", "c1", "granted", "agents", "4", "agent", "s1", "h2", "alice"}},
		{&orchestratorSDK.FleetPlacementConsentRequest{ID: "c2", State: "refused", By: "bob", Reason: "busy",
			Move: orchestratorSDK.FleetPlacementConsentMove{SpecName: "ci", SpecGeneration: 2, Class: "ci", WorkID: "s9", SourceHost: "h3"}},
			[]string{"c2", "refused", "ci", "s9", "h3", "bob", "busy"}},
		{&orchestratorSDK.ListFleetPlacementActuationsResponse{Actuations: []*orchestratorSDK.FleetPlacementActuation{{ID: "a1", Outcome: "admission_refused",
			SpecName: "agents", SpecGeneration: 4, Role: "agent", WorkID: "s1", FromHost: "h2", ToHost: "h1", Detail: "h1 is full",
			OrderedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}}, Count: 1},
			[]string{"OUTCOME", "ORDERED", "a1", "admission_refused", "agents", "4", "s1", "h2", "h1", "2026-12-14T09:00:00Z", "h1 is full"}},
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
	var unordered bytes.Buffer
	if err := formatFleetPlacement(&orchestratorSDK.ListFleetPlacementActuationsResponse{Actuations: []*orchestratorSDK.FleetPlacementActuation{
		{ID: "a2", Outcome: "failed", Detail: "relocation failed"}}, Count: 1}, "table", &unordered); err != nil {
		t.Fatalf("actuation with no time: %v", err)
	}
	if strings.Contains(unordered.String(), "0001-01-01") || !strings.Contains(unordered.String(), "relocation failed") {
		t.Fatalf("an unset ordered time must print an empty cell, not the zero time:\n%s", unordered.String())
	}
	if placementTime(time.Time{}) != "" {
		t.Fatalf("placementTime(zero) = %q, want empty", placementTime(time.Time{}))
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
