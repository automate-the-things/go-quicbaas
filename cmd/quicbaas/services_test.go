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
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	servicesSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

// fakeServicesClient records each verb and the argument it received.
type fakeServicesClient struct {
	calls   []string
	signed  *servicesSDK.SignedManifest
	release *servicesSDK.SignedRelease
	// signedJob is the job DeployJob received.
	signedJob *servicesSDK.SignedJob
	err       error
}

func (f *fakeServicesClient) rec(verb, name string) (*servicesSDK.Record, error) {
	f.calls = append(f.calls, verb+" "+name)
	if f.err != nil {
		return nil, f.err
	}
	return &servicesSDK.Record{Tenant: "acme", Name: name, State: "running", Verb: verb, Revision: 3,
		KeyID: "k", Grants: map[string]string{"rbac": "rbac:acme/" + name, "certificate": "certificate:acme/" + name}}, nil
}

func (f *fakeServicesClient) manifest(verb string, m *servicesSDK.SignedManifest) (*servicesSDK.Record, error) {
	f.signed = m
	return f.rec(verb, "web")
}

func (f *fakeServicesClient) Deploy(_ context.Context, m *servicesSDK.SignedManifest) (*servicesSDK.Record, error) {
	return f.manifest("deploy", m)
}
func (f *fakeServicesClient) Redeploy(_ context.Context, r *servicesSDK.SignedRelease) (*servicesSDK.Record, error) {
	f.release = r
	return f.rec("redeploy", "web")
}
func (f *fakeServicesClient) Undeploy(_ context.Context, name string) error {
	_, err := f.rec("undeploy", name)
	return err
}
func (f *fakeServicesClient) Start(_ context.Context, n string) (*servicesSDK.Record, error) {
	return f.rec("start", n)
}
func (f *fakeServicesClient) Stop(_ context.Context, n string) (*servicesSDK.Record, error) {
	return f.rec("stop", n)
}
func (f *fakeServicesClient) Resume(_ context.Context, n string) (*servicesSDK.Record, error) {
	return f.rec("resume", n)
}
func (f *fakeServicesClient) Restart(_ context.Context, n string) (*servicesSDK.Record, error) {
	return f.rec("restart", n)
}

func (f *fakeServicesClient) job(verb, name string) (*servicesSDK.JobRecord, error) {
	f.calls = append(f.calls, verb+" "+name)
	if f.err != nil {
		return nil, f.err
	}
	return &servicesSDK.JobRecord{Tenant: "acme", Name: name, Generation: "g1", Runs: 4, SchedulerJob: 9007199254740993,
		KeyID: "k", Grants: map[string]string{"rbac": "rbac:acme/" + name, "certificate": "certificate:acme/" + name},
		Manifest: json.RawMessage(`{"name":"` + name + `","completions":3}`)}, nil
}

func (f *fakeServicesClient) DeployJob(_ context.Context, j *servicesSDK.SignedJob) (*servicesSDK.JobRecord, error) {
	f.signedJob = j
	return f.job("deploy job", "report")
}
func (f *fakeServicesClient) UndeployJob(_ context.Context, n string) error {
	_, err := f.job("undeploy job", n)
	return err
}
func (f *fakeServicesClient) GetJob(_ context.Context, n string) (*servicesSDK.JobRecord, error) {
	return f.job("get job", n)
}
func (f *fakeServicesClient) ListJobs(context.Context) ([]*servicesSDK.JobRecord, error) {
	rec, err := f.job("list jobs", "report")
	if err != nil {
		return nil, err
	}
	return []*servicesSDK.JobRecord{rec}, nil
}

func withFakeServices(t *testing.T, fake *fakeServicesClient) {
	t.Helper()
	origFactory, origTimeout, origOutput, origStdin := servicesClientFactory, globalTimeout, servicesOutputFmt, servicesStdin
	servicesClientFactory = func() (servicesSDK.Client, error) { return fake, nil }
	globalTimeout = 5 * time.Second
	t.Cleanup(func() {
		servicesClientFactory, globalTimeout, servicesOutputFmt, servicesStdin = origFactory, origTimeout, origOutput, origStdin
		servicesManifest = ""
	})
}

func runServicesCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newServicesCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func writeSignedManifest(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "web.signed.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const signedManifestJSON = `{"payload":"eyJuYW1lIjoid2ViIn0=","key_id":"k","signature":"AQI="}`

func TestServicesCLI_DeployReadsTheSignedManifest(t *testing.T) {
	fake := &fakeServicesClient{}
	withFakeServices(t, fake)
	// The manifest is a unit of an init, a main and a sidecar container,
	// signed as an operator signs it; the CLI sends it as signed, so the
	// server verifies every container.
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	unit := serviceplanetest.Manifest("acme", "web")
	image := func(name string) serviceplane.Image {
		return serviceplane.Image{
			Reference:  "registry.example.internal/" + name,
			Digest:     "sha256:" + strings.Repeat("cd", 32),
			Provenance: "slsa://registry.example.internal/" + name,
		}
	}
	unit.Containers = []serviceplane.Container{
		{Name: "migrate", Role: serviceplane.RoleInit, Image: image("migrate")},
		{Name: "web", Role: serviceplane.RoleMain, Image: image("web")},
		{Name: "proxy", Role: serviceplane.RoleSidecar, Image: image("proxy")},
	}
	sm, err := serviceplane.Sign(unit, "k", key)
	if err != nil {
		t.Fatal(err)
	}
	file, err := json.Marshal(sm)
	if err != nil {
		t.Fatal(err)
	}
	out, err := runServicesCLI(t, "deploy", "--manifest", writeSignedManifest(t, string(file)))
	if err != nil {
		t.Fatal(err)
	}
	if fake.signed == nil || !bytes.Equal(fake.signed.Payload, sm.Payload) || fake.signed.KeyID != "k" || !bytes.Equal(fake.signed.Signature, sm.Signature) {
		t.Fatalf("sent %+v", fake.signed)
	}
	verified, err := serviceplane.Keyring{"k": pub}.Verify(&serviceplane.SignedManifest{
		Payload: fake.signed.Payload, KeyID: fake.signed.KeyID, Signature: fake.signed.Signature,
	})
	if err != nil {
		t.Fatalf("the sent manifest does not verify: %v", err)
	}
	if !reflect.DeepEqual(verified.Containers, unit.Containers) {
		t.Fatalf("sent containers = %+v, want %+v", verified.Containers, unit.Containers)
	}
	for _, want := range []string{"Name:", "web", "running", "certificate=certificate:acme/web, rbac=rbac:acme/web"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}

	servicesStdin = strings.NewReader(signedManifestJSON)
	servicesOutputFmt = "json"
	out, err = runServicesCLI(t, "redeploy", "--release", "-", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	if fake.release == nil || string(fake.release.Payload) != `{"name":"web"}` || fake.release.KeyID != "k" || len(fake.release.Signature) != 2 {
		t.Fatalf("sent release %+v", fake.release)
	}
	var rec servicesSDK.Record
	if err := json.Unmarshal([]byte(out), &rec); err != nil || rec.Verb != "redeploy" || rec.Revision != 3 {
		t.Fatalf("json output %q: %+v, %v", out, rec, err)
	}
}

func TestServicesCLI_DeployKeepsProbes(t *testing.T) {
	fake := &fakeServicesClient{}
	withFakeServices(t, fake)
	rt := serviceplanetest.NewRuntime(t)
	n := func(v int) *int { return &v }
	m := serviceplanetest.Manifest("acme", "web")
	m.Ports = []serviceplane.Port{{Name: "http", Port: 8080, Protocol: "tcp"}}
	m.Containers[0].LivenessProbe = &serviceplane.Probe{
		HTTPGet:       &serviceplane.HTTPGetProbe{Path: "/healthz", Port: "http"},
		PeriodSeconds: n(7), TimeoutSeconds: n(2), FailureThreshold: n(4), SuccessThreshold: n(1), InitialDelaySeconds: n(3),
	}
	m.Containers[0].ReadinessProbe = &serviceplane.Probe{
		Exec:          &serviceplane.ExecProbe{Command: []string{"/bin/ready", "--quick"}},
		PeriodSeconds: n(5), TimeoutSeconds: n(1), FailureThreshold: n(2), SuccessThreshold: n(2), InitialDelaySeconds: n(0),
	}
	m.Containers[0].StartupProbe = &serviceplane.Probe{
		TCPSocket:     &serviceplane.TCPSocketProbe{Port: "http"},
		PeriodSeconds: n(1), TimeoutSeconds: n(3), FailureThreshold: n(30), SuccessThreshold: n(1), InitialDelaySeconds: n(4),
	}
	m.RestartPolicy = serviceplane.RestartOnFailure
	sm, err := serviceplane.Sign(m, serviceplanetest.KeyID, rt.Key)
	if err != nil {
		t.Fatal(err)
	}
	file, err := json.Marshal(sm)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runServicesCLI(t, "deploy", "--manifest", writeSignedManifest(t, string(file))); err != nil {
		t.Fatal(err)
	}
	if fake.signed == nil {
		t.Fatal("the CLI sent no manifest")
	}
	got, err := rt.Verifier.Verify(&serviceplane.SignedManifest{
		Payload: fake.signed.Payload, KeyID: fake.signed.KeyID, Signature: fake.signed.Signature,
	})
	if err != nil {
		t.Fatalf("the sent manifest does not verify: %v", err)
	}
	if !reflect.DeepEqual(got.Containers, m.Containers) || got.RestartPolicy != m.RestartPolicy {
		t.Fatalf("sent containers = %+v, policy %q; want %+v, %q", got.Containers, got.RestartPolicy, m.Containers, m.RestartPolicy)
	}
}

func TestServicesCLI_NamedVerbsAndList(t *testing.T) {
	fake := &fakeServicesClient{}
	withFakeServices(t, fake)
	for _, verb := range []string{"start", "stop", "resume", "restart", "undeploy"} {
		if _, err := runServicesCLI(t, verb, "web"); err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
	}
	for _, sub := range newServicesCommand().Commands() {
		for _, name := range append([]string{sub.Name()}, sub.Aliases...) {
			if name == "get" || name == "list" {
				t.Fatalf("services %s is still a subcommand", name)
			}
		}
	}
	for _, gone := range []string{"get", "list"} {
		if _, err := runServicesCLI(t, gone, "web"); err == nil {
			t.Fatalf("services %s is not a command and ran", gone)
		}
	}
	want := []string{"start web", "stop web", "resume web", "restart web", "undeploy web"}
	if strings.Join(fake.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
}

func TestServicesCLI_RefusesBadManifestsAndSurfacesErrors(t *testing.T) {
	fake := &fakeServicesClient{}
	withFakeServices(t, fake)
	for _, args := range [][]string{
		{"deploy"},
		{"deploy", "--manifest", filepath.Join(t.TempDir(), "missing.json")},
		{"deploy", "--manifest", writeSignedManifest(t, "not json")},
		{"deploy", "--manifest", writeSignedManifest(t, `{"payload":"eA==","key_id":"k"}`)},
		{"redeploy"},
		{"redeploy", "--manifest", writeSignedManifest(t, signedManifestJSON)},
		{"redeploy", "--release", writeSignedManifest(t, "not json")},
		{"redeploy", "--release", writeSignedManifest(t, `{"payload":"eA==","key_id":"k"}`)},
	} {
		if _, err := runServicesCLI(t, args...); err == nil {
			t.Fatalf("%v succeeded", args)
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("a refused manifest reached the client: %v", fake.calls)
	}
	if _, err := runServicesCLI(t, "start"); err == nil {
		t.Fatal("start without a name succeeded")
	}
	fake.err = errors.New("service not found")
	if _, err := runServicesCLI(t, "stop", "web"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("stop error = %v", err)
	}
	var bad *InvalidSignedManifestError
	if _, err := readSignedManifest(""); !errors.As(err, &bad) {
		t.Fatalf("empty path = %v", err)
	}
	var badRelease *InvalidSignedReleaseError
	if _, err := readSignedRelease(""); !errors.As(err, &badRelease) {
		t.Fatalf("empty release path = %v", err)
	}
}
