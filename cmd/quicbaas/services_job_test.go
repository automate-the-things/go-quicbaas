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
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	servicesSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

func TestServicesJobCmd_TheFourVerbs(t *testing.T) {
	fake := &fakeServicesClient{}
	withFakeServices(t, fake)
	manifest := writeSignedManifest(t, signedManifestJSON)
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"deploy", "--manifest", manifest}, []string{"Name:", "report", "Generation:", "g1", "Runs:", "9007199254740993",
			"certificate=certificate:acme/report, rbac=rbac:acme/report"}},
		{[]string{"get", "report"}, []string{"Name:", "report", "Tenant:", "acme"}},
		{[]string{"list"}, []string{"NAME", "SCHEDULER JOB", "report", "9007199254740993"}},
		{[]string{"undeploy", "report"}, []string{"Undeployed job:", "report"}},
	} {
		out, err := runServicesCLI(t, append([]string{"job"}, c.args...)...)
		if err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Fatalf("%v output lacks %q:\n%s", c.args, want, out)
			}
		}
	}
	if j := fake.signedJob; j == nil || string(j.Payload) != `{"name":"web"}` || j.KeyID != "k" || len(j.Signature) != 2 {
		t.Fatalf("sent %+v", j)
	}
	want := []string{"deploy job report", "get job report", "list jobs report", "undeploy job report"}
	if !reflect.DeepEqual(fake.calls, want) {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
}

func TestServicesJobCmd_JSONAndYAML(t *testing.T) {
	withFakeServices(t, &fakeServicesClient{})
	out, err := runServicesCLI(t, "job", "list", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	var recs []servicesSDK.JobRecord
	if err := json.Unmarshal([]byte(out), &recs); err != nil || len(recs) != 1 || recs[0].Name != "report" || recs[0].Runs != 4 {
		t.Fatalf("json output %q: %+v, %v", out, recs, err)
	}
	if out, err = runServicesCLI(t, "job", "get", "report", "--output", "yaml"); err != nil {
		t.Fatal(err)
	}
	var rec struct {
		SchedulerJob uint64 `yaml:"scheduler_job"`
		Manifest     struct {
			Name        string
			Completions int
		}
	}
	if err := yaml.Unmarshal([]byte(out), &rec); err != nil || rec.SchedulerJob != 9007199254740993 || rec.Manifest.Name != "report" || rec.Manifest.Completions != 3 {
		t.Fatalf("yaml output %q: %+v, %v", out, rec, err)
	}
}

func TestServicesJobCmd_RefusesBadInputAndSurfacesErrors(t *testing.T) {
	fake := &fakeServicesClient{}
	withFakeServices(t, fake)
	for _, args := range [][]string{
		{"job", "deploy"},
		{"job", "deploy", "--manifest", filepath.Join(t.TempDir(), "missing.json")},
		{"job", "deploy", "--manifest", writeSignedManifest(t, `{"payload":"eA==","key_id":"k"}`)},
		{"job", "get"},
		{"job", "undeploy"},
		{"job", "list", "report"},
	} {
		if _, err := runServicesCLI(t, args...); err == nil {
			t.Fatalf("%v succeeded", args)
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("a refused command reached the client: %v", fake.calls)
	}
	fake.err = errors.New("job refused")
	for _, args := range [][]string{
		{"job", "deploy", "--manifest", writeSignedManifest(t, signedManifestJSON)},
		{"job", "get", "report"}, {"job", "list"}, {"job", "undeploy", "report"},
	} {
		if _, err := runServicesCLI(t, args...); err == nil || !strings.Contains(err.Error(), "job refused") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
}
