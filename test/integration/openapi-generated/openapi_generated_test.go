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

//go:build integration

// Package openapigenerated is the integration feature of SPEC row
// openapi-generated: every node of the running cluster serves, at
// /docs/openapi.yaml, the OpenAPI document generated from its REST route
// table, and that document holds every operation of the checked-in
// api/openapi/quicbaas-v1.yaml (which the unit guard holds equal to the base
// build's table).
package openapigenerated

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// checkedInDocument is the generated document in the repository, relative
// to this package.
var checkedInDocument = filepath.Join("..", "..", "..", "api", "openapi", "quicbaas-v1.yaml")

// featureTagPrefixes are the routes a feature build tag adds to the served
// table but not to the checked-in base document.
var featureTagPrefixes = []string{"/api/v1/rag"}

func TestMain(m *testing.M) {
	if err := waitForCluster(); err != nil {
		fmt.Fprintf(os.Stderr, "openapi-generated: %v\n", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func waitForCluster() error {
	client := helpers.NewHTTPClient(5 * time.Second)
	endpoint := helpers.GetRESTEndpoints()[0]
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		resp, err := client.Get(endpoint + "/api/v1/health/ready")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("cluster at %s not ready after 3m", endpoint)
}

type document struct {
	OpenAPI string `yaml:"openapi"`
	Info    struct {
		Description string `yaml:"description"`
	} `yaml:"info"`
	Paths map[string]map[string]struct {
		OperationID string `yaml:"operationId"`
		Auth        string `yaml:"x-quicbaas-auth"`
		Permission  string `yaml:"x-quicbaas-permission"`
	} `yaml:"paths"`
}

// operations returns "<method> <path>" -> "<auth> <permission>" of doc.
func (d document) operations() map[string]string {
	ops := make(map[string]string)
	for path, item := range d.Paths {
		for method, op := range item {
			ops[method+" "+path] = op.Auth + " " + op.Permission
		}
	}
	return ops
}

func parse(t *testing.T, what string, raw []byte) document {
	t.Helper()
	var doc document
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", what, err)
	}
	if doc.OpenAPI != "3.0.3" {
		t.Fatalf("%s: openapi version %q, want 3.0.3", what, doc.OpenAPI)
	}
	if !strings.Contains(doc.Info.Description, "Generated from the REST route table") {
		t.Fatalf("%s is not the document generated from the route table: %q", what, doc.Info.Description)
	}
	if len(doc.Paths) == 0 {
		t.Fatalf("%s has no paths", what)
	}
	return doc
}

func fetch(t *testing.T, client *http.Client, url string) []byte {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read GET %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", url, resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/x-yaml" {
		t.Fatalf("GET %s: content type %q, want application/x-yaml", url, ct)
	}
	return body
}

func featureTagged(op string) bool {
	_, path, _ := strings.Cut(op, " ")
	for _, prefix := range featureTagPrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// TestOpenAPIGenerated_NodesServeTheGeneratedDocument fetches the document
// from every node: each holds every checked-in operation with the same auth
// posture and permission, adds only feature-tagged routes, and all nodes
// serve the same document.
func TestOpenAPIGenerated_NodesServeTheGeneratedDocument(t *testing.T) {
	raw, err := os.ReadFile(checkedInDocument)
	if err != nil {
		t.Fatalf("read checked-in document: %v", err)
	}
	want := parse(t, checkedInDocument, raw).operations()

	client := helpers.NewHTTPClient(30 * time.Second)
	var first []byte
	for i, endpoint := range helpers.GetRESTEndpoints() {
		url := endpoint + "/docs/openapi.yaml"
		served := fetch(t, client, url)
		got := parse(t, url, served).operations()

		var missing, changed, extra []string
		for op, posture := range want {
			switch gotPosture, ok := got[op]; {
			case !ok:
				missing = append(missing, op)
			case gotPosture != posture:
				changed = append(changed, fmt.Sprintf("%s: served %q, checked in %q", op, gotPosture, posture))
			}
		}
		for op := range got {
			if _, ok := want[op]; !ok && !featureTagged(op) {
				extra = append(extra, op)
			}
		}
		sort.Strings(missing)
		sort.Strings(changed)
		sort.Strings(extra)
		if len(missing)+len(changed)+len(extra) > 0 {
			t.Errorf("%s differs from %s:\nmissing: %v\nchanged: %v\nnot checked in: %v",
				url, checkedInDocument, missing, changed, extra)
		}

		if i == 0 {
			first = served
		} else if string(served) != string(first) {
			t.Errorf("%s serves a different document from node 1", url)
		}
	}
}
