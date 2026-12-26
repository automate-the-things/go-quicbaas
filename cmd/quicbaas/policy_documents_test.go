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
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
)

// fakePolicyDocuments records the last request of each verb and answers a
// document built from it.
type fakePolicyDocuments struct {
	put *policydocuments.PutRequest
	get *policydocuments.GetRequest
}

func (f *fakePolicyDocuments) Put(_ context.Context, req *policydocuments.PutRequest) (*policydocuments.Document, error) {
	f.put = req
	return &policydocuments.Document{
		Tenant: req.TenantID, Kind: req.Kind, Name: req.Name, Version: req.Version, Spec: req.Spec, KeyID: "key-1",
	}, nil
}

func (f *fakePolicyDocuments) Get(_ context.Context, req *policydocuments.GetRequest) (*policydocuments.Document, error) {
	f.get = req
	return &policydocuments.Document{
		Tenant: req.TenantID, Kind: req.Kind, Name: req.Name, Version: 3, Spec: json.RawMessage(`{"intake":"open"}`),
	}, nil
}

func useFakePolicyDocuments(t *testing.T, client *fakePolicyDocuments) {
	t.Helper()
	oldFactory, oldTenant, oldTimeout := policyDocumentsClientFactory, globalTenantID, globalTimeout
	oldFmt, oldVersion, oldSpec, oldFile := policyOutputFmt, policyVersion, policySpec, policyFile
	policyDocumentsClientFactory = func() (policydocuments.Client, error) { return client, nil }
	globalTenantID, globalTimeout = "acme", 5*time.Second
	policyOutputFmt, policyVersion, policySpec, policyFile = "table", 0, "", ""
	t.Cleanup(func() {
		policyDocumentsClientFactory, globalTenantID, globalTimeout = oldFactory, oldTenant, oldTimeout
		policyOutputFmt, policyVersion, policySpec, policyFile = oldFmt, oldVersion, oldSpec, oldFile
	})
}

func runPolicyCommand(args ...string) (string, error) {
	cmd := newPolicyCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestPolicyCommand_PutReachesClient(t *testing.T) {
	fake := &fakePolicyDocuments{}
	useFakePolicyDocuments(t, fake)
	out, err := runPolicyCommand("put", "admission", "intake", "--version", "2", "--spec", `{"intake":"open"}`)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if fake.put == nil || fake.put.TenantID != "acme" || fake.put.Kind != "admission" || fake.put.Name != "intake" ||
		fake.put.Version != 2 || string(fake.put.Spec) != `{"intake":"open"}` {
		t.Errorf("put request = %+v", fake.put)
	}
	for _, want := range []string{"TENANT", "KEY_ID", "acme", "admission", "intake", "key-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output lacks %q:\n%s", want, out)
		}
	}
}

func TestPolicyCommand_PutReadsSpecFile(t *testing.T) {
	fake := &fakePolicyDocuments{}
	useFakePolicyDocuments(t, fake)
	path := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(path, []byte(`{"intake":"closed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runPolicyCommand("put", "admission", "intake", "--version", "1", "-f", path); err != nil {
		t.Fatalf("put: %v", err)
	}
	if fake.put == nil || string(fake.put.Spec) != `{"intake":"closed"}` {
		t.Errorf("put request = %+v", fake.put)
	}
}

func TestPolicyCommand_PutRefusesSpecSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"both", []string{"--spec", `{}`, "-f", path}, true},
		{"neither", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakePolicyDocuments{}
			useFakePolicyDocuments(t, fake)
			_, err := runPolicyCommand(append([]string{"put", "admission", "intake"}, tc.args...)...)
			var sourceErr *PolicySpecSourceError
			if !errors.As(err, &sourceErr) || sourceErr.Both != tc.want {
				t.Fatalf("err = %v, want a PolicySpecSourceError", err)
			}
			if fake.put != nil {
				t.Error("a refused put must not reach the client")
			}
		})
	}
}

func TestPolicyCommand_PutRefusesBadSpec(t *testing.T) {
	fake := &fakePolicyDocuments{}
	useFakePolicyDocuments(t, fake)
	_, err := runPolicyCommand("put", "admission", "intake", "-f", filepath.Join(t.TempDir(), "missing.json"))
	var fileErr *PolicySpecFileError
	if !errors.As(err, &fileErr) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: err = %v, want a PolicySpecFileError", err)
	}
	_, err = runPolicyCommand("put", "admission", "intake", "--spec", `{not json`)
	var jsonErr *PolicySpecJSONError
	if !errors.As(err, &jsonErr) {
		t.Errorf("bad JSON: err = %v, want a PolicySpecJSONError", err)
	}
	if fake.put != nil {
		t.Error("a refused put must not reach the client")
	}
}

func TestPolicyCommand_GetJSONCarriesSpec(t *testing.T) {
	fake := &fakePolicyDocuments{}
	useFakePolicyDocuments(t, fake)
	out, err := runPolicyCommand("get", "admission", "intake", "-o", "json")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if fake.get == nil || fake.get.TenantID != "acme" || fake.get.Kind != "admission" || fake.get.Name != "intake" {
		t.Errorf("get request = %+v", fake.get)
	}
	var doc policydocuments.Document
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json output %q: %v", out, err)
	}
	var spec map[string]interface{}
	if err := json.Unmarshal(doc.Spec, &spec); err != nil || spec["intake"] != "open" || doc.Version != 3 {
		t.Errorf("document = %+v", doc)
	}
}

// An invalid output format is refused before the put reaches the client, so a
// typo never reports failure after the policy has been applied.
func TestPolicyCommand_InvalidOutputFormatNeverReachesClient(t *testing.T) {
	fake := &fakePolicyDocuments{}
	useFakePolicyDocuments(t, fake)
	if _, err := runPolicyCommand("put", "intake", "default", "--spec", `{"intake":"closed"}`, "-o", "jsno"); err == nil {
		t.Fatal("put with -o jsno succeeded")
	}
	if fake.put != nil {
		t.Errorf("a put with an invalid output format reached the client: %+v", fake.put)
	}
	if _, err := runPolicyCommand("get", "intake", "default", "-o", "xml"); err == nil {
		t.Fatal("get with -o xml succeeded")
	}
	if fake.get != nil {
		t.Errorf("a get with an invalid output format reached the client: %+v", fake.get)
	}
}

// YAML output renders the spec as a mapping a YAML consumer can address,
// with integers kept exact.
func TestPolicyCommand_YAMLRendersSpecAsMapping(t *testing.T) {
	fake := &fakePolicyDocuments{}
	useFakePolicyDocuments(t, fake)
	out, err := runPolicyCommand("put", "spend", "cap", "--version", "18446744073709551615",
		"--spec", `{"intake":"closed","limit":9007199254740993,"flag":"true","windows":[{"n":1}]}`, "-o", "yaml")
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	var doc struct {
		Version uint64 `yaml:"version"`
		KeyID   string `yaml:"key_id"`
		Spec    struct {
			Intake  string           `yaml:"intake"`
			Limit   uint64           `yaml:"limit"`
			Flag    string           `yaml:"flag"`
			Windows []map[string]int `yaml:"windows"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("yaml output %q: %v", out, err)
	}
	if doc.Spec.Intake != "closed" || doc.Spec.Limit != 9007199254740993 || doc.Spec.Flag != "true" ||
		len(doc.Spec.Windows) != 1 || doc.Spec.Windows[0]["n"] != 1 || doc.Version != 18446744073709551615 || doc.KeyID != "key-1" {
		t.Errorf("yaml document = %+v from:\n%s", doc, out)
	}
}

func TestPolicyCommand_RegisteredOnRoot(t *testing.T) {
	for _, sub := range []string{"put", "get"} {
		found, _, err := rootCmd.Find([]string{"policy", sub})
		if err != nil || found.Name() != sub {
			t.Errorf("policy %s is not registered: %v", sub, err)
		}
	}
}
