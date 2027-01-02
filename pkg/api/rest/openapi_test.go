//go:build rest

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

package rest

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// updateOpenAPI rewrites the checked-in OpenAPI document from the route
// table; `make openapi` passes it.
var updateOpenAPI = flag.Bool("update-openapi", false, "rewrite "+OpenAPIDocumentPath+" from the route table")

// openAPIDocumentFile is the checked-in document, relative to this package.
var openAPIDocumentFile = filepath.Join("..", "..", "..", filepath.FromSlash(OpenAPIDocumentPath))

// checkedInRoutes is the route table the checked-in document describes: the
// base build's table. A feature tag (rag) adds routes the served document
// carries but the checked-in one does not, as with the route goldens.
func checkedInRoutes() []RouteSpec {
	tagged := make(map[string]bool)
	for _, spec := range ragRouteSpecs() {
		tagged[spec.Method+" "+spec.Pattern] = true
	}
	var out []RouteSpec
	for _, spec := range Routes() {
		if !tagged[spec.Method+" "+spec.Pattern] {
			out = append(out, spec)
		}
	}
	return out
}

// openAPIDrift reports how the checked-in document differs from the one
// generated now: nil when they are equal byte for byte.
func openAPIDrift(generated, checkedIn []byte) error {
	if bytes.Equal(generated, checkedIn) {
		return nil
	}
	gotOps, err := openAPIOperations(generated)
	if err != nil {
		return fmt.Errorf("parse generated document: %w", err)
	}
	wantOps, err := openAPIOperations(checkedIn)
	if err != nil {
		return fmt.Errorf("parse %s: %w", OpenAPIDocumentPath, err)
	}
	var diff []string
	for op := range gotOps {
		if !wantOps[op] {
			diff = append(diff, "route not in the document: "+op)
		}
	}
	for op := range wantOps {
		if !gotOps[op] {
			diff = append(diff, "documented route not in the route table: "+op)
		}
	}
	if len(diff) == 0 {
		diff = append(diff, "operation details differ")
	}
	return fmt.Errorf("%s differs from the route table (run `make openapi`): %s",
		OpenAPIDocumentPath, strings.Join(diff, "; "))
}

// openAPIOperations returns the "<method> <path>" set of an OpenAPI document.
func openAPIOperations(doc []byte) (map[string]bool, error) {
	var parsed struct {
		OpenAPI string                            `yaml:"openapi"`
		Paths   map[string]map[string]interface{} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(doc, &parsed); err != nil {
		return nil, err
	}
	if parsed.OpenAPI == "" {
		return nil, fmt.Errorf("no openapi version")
	}
	ops := make(map[string]bool)
	for path, item := range parsed.Paths {
		for method := range item {
			ops[method+" "+path] = true
		}
	}
	return ops, nil
}

// TestOpenAPIDocument_MatchesRouteTable is the CI guard of SPEC row
// openapi-generated: the checked-in document must be exactly what the route
// table generates.
func TestOpenAPIDocument_MatchesRouteTable(t *testing.T) {
	generated, err := OpenAPIDocument(checkedInRoutes())
	require.NoError(t, err)

	if *updateOpenAPI {
		require.NoError(t, os.WriteFile(openAPIDocumentFile, generated, 0o644))
		return
	}
	checkedIn, err := os.ReadFile(openAPIDocumentFile)
	require.NoError(t, err)
	if err := openAPIDrift(generated, checkedIn); err != nil {
		t.Fatal(err)
	}
}

// TestOpenAPIDrift_FailsWhenTableAndDocumentDiffer proves the guard above
// can fail: a route added to or removed from the table, or a changed
// permission, each makes the checked-in document differ.
func TestOpenAPIDrift_FailsWhenTableAndDocumentDiffer(t *testing.T) {
	routes := checkedInRoutes()
	checkedIn, err := OpenAPIDocument(routes)
	require.NoError(t, err)
	require.NoError(t, openAPIDrift(checkedIn, checkedIn))

	t.Run("route added", func(t *testing.T) {
		added := append(append([]RouteSpec{}, routes...), RouteSpec{
			Method: "GET", Pattern: "/api/v1/openapi-drift-probe", Auth: RouteAuthSession,
		})
		gen, err := OpenAPIDocument(added)
		require.NoError(t, err)
		err = openAPIDrift(gen, checkedIn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "route not in the document: get /api/v1/openapi-drift-probe")
	})
	t.Run("route removed", func(t *testing.T) {
		gen, err := OpenAPIDocument(routes[1:])
		require.NoError(t, err)
		err = openAPIDrift(gen, checkedIn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "documented route not in the route table")
	})
	t.Run("permission changed", func(t *testing.T) {
		changed := append([]RouteSpec{}, routes...)
		i := -1
		for j, spec := range changed {
			if spec.Auth == RouteAuthPermission {
				i = j
				break
			}
		}
		require.GreaterOrEqual(t, i, 0, "the route table has a permission route")
		changed[i].Action += "-changed"
		gen, err := OpenAPIDocument(changed)
		require.NoError(t, err)
		err = openAPIDrift(gen, checkedIn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "operation details differ")
	})
	t.Run("unparseable document", func(t *testing.T) {
		require.Error(t, openAPIDrift(checkedIn, []byte("paths: [")))
	})
}

// TestOpenAPIDocument_EveryRouteOnce checks every route of the table is one
// operation of the document, with its auth posture and permission.
func TestOpenAPIDocument_EveryRouteOnce(t *testing.T) {
	routes := Routes()
	doc, err := OpenAPIDocument(routes)
	require.NoError(t, err)

	ops, err := openAPIOperations(doc)
	require.NoError(t, err)
	assert.Len(t, ops, len(routes))
	for _, spec := range routes {
		path, _, err := openAPIPath(spec.Pattern)
		require.NoError(t, err)
		assert.True(t, ops[openAPIMethods[spec.Method]+" "+path], "route %s %s missing", spec.Method, spec.Pattern)
	}

	var parsed struct {
		Paths map[string]map[string]openAPIOp `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(doc, &parsed))
	for _, spec := range routes {
		path, _, _ := openAPIPath(spec.Pattern)
		op := parsed.Paths[path][openAPIMethods[spec.Method]]
		switch spec.Auth {
		case RouteAuthPublic:
			assert.Equal(t, "public", op.Auth, path)
			assert.Empty(t, op.Security, path)
		case RouteAuthSession:
			assert.Equal(t, "session", op.Auth, path)
			assert.Equal(t, []map[string][]string{{"bearerAuth": {}}}, op.Security, path)
		case RouteAuthPermission:
			assert.Equal(t, "permission", op.Auth, path)
			assert.Equal(t, spec.Resource+":"+spec.Action, op.Permission, path)
			assert.Equal(t, []map[string][]string{{"bearerAuth": {}}}, op.Security, path)
		}
	}
}

func TestOpenAPIDocument_ConvertsChiPatterns(t *testing.T) {
	doc, err := OpenAPIDocument([]RouteSpec{
		{Method: "DELETE", Pattern: "/api/v1/objects/*", Auth: RouteAuthPermission, Resource: "objects", Action: "delete"},
		{Method: "GET", Pattern: "/api/v1/nodes/{id:[0-9]+}/shards/{shard}", Auth: RouteAuthSession},
		{Method: "GET", Pattern: "/api/v1/metrics/", Auth: RouteAuthPublic},
		{Method: "GET", Pattern: "/api/v1/metrics", Auth: RouteAuthPublic},
	})
	require.NoError(t, err)

	var parsed struct {
		Paths map[string]map[string]openAPIOp `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(doc, &parsed))

	del := parsed.Paths["/api/v1/objects/{rest}"]["delete"]
	assert.Equal(t, "delete_api_v1_objects_rest", del.OperationID)
	assert.Equal(t, []string{"objects"}, del.Tags)
	require.Len(t, del.Parameters, 1)
	assert.Equal(t, "rest", del.Parameters[0].Name)
	assert.True(t, del.Parameters[0].Wildcard)
	assert.Equal(t, "objects:delete", del.Permission)

	get := parsed.Paths["/api/v1/nodes/{id}/shards/{shard}"]["get"]
	assert.Equal(t, "get_api_v1_nodes_id_shards_shard", get.OperationID)
	require.Len(t, get.Parameters, 2)
	assert.Equal(t, "id", get.Parameters[0].Name)
	assert.Equal(t, "[0-9]+", get.Parameters[0].Schema["pattern"])
	assert.Equal(t, "shard", get.Parameters[1].Name)
	assert.True(t, get.Parameters[1].Required)

	assert.Equal(t, "get_api_v1_metrics_slash", parsed.Paths["/api/v1/metrics/"]["get"].OperationID)
	assert.Equal(t, "get_api_v1_metrics", parsed.Paths["/api/v1/metrics"]["get"].OperationID)
}

// TestOpenAPIDocument_AdmissionListNamesItsTenant checks that the orphaned
// admission list documents the query parameter without which it answers 400.
func TestOpenAPIDocument_AdmissionListNamesItsTenant(t *testing.T) {
	checkedIn, err := os.ReadFile(openAPIDocumentFile)
	require.NoError(t, err)
	var parsed struct {
		Paths map[string]map[string]openAPIOp `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(checkedIn, &parsed))

	list, ok := parsed.Paths["/api/v1/agent-accounts/admissions"]["get"]
	require.True(t, ok, "the admission list is not in the document")
	assert.Equal(t, []openAPIParam{{
		Name: "tenant_id", In: "query", Required: true, Schema: map[string]string{"type": "string"},
	}}, list.Parameters)
}

// TestOpenAPIDocument_RefusesRoutesItCannotDescribe drives every refusal:
// a route the document cannot hold fails generation instead of being
// dropped, which would let the document and the table differ.
func TestOpenAPIDocument_RefusesRoutesItCannotDescribe(t *testing.T) {
	cases := []struct {
		name string
		spec []RouteSpec
		want string
	}{
		{"unknown method", []RouteSpec{{Method: "CONNECT", Pattern: "/ui/*"}}, `method "CONNECT" has no OpenAPI operation`},
		{"empty method", []RouteSpec{{Method: "", Pattern: "/x"}}, `method "" has no OpenAPI operation`},
		{"empty query parameter", []RouteSpec{{Method: "GET", Pattern: "/x", Query: []string{""}}}, `query parameter "" is empty or named twice`},
		{"repeated query parameter", []RouteSpec{{Method: "GET", Pattern: "/x", Query: []string{"a", "a"}}}, `query parameter "a" is empty or named twice`},
		{"relative pattern", []RouteSpec{{Method: "GET", Pattern: "x"}}, "does not start with /"},
		{"unclosed parameter", []RouteSpec{{Method: "GET", Pattern: "/x/{id"}}, "unclosed path parameter"},
		{"unopened parameter", []RouteSpec{{Method: "GET", Pattern: "/x/id}"}}, "unopened path parameter"},
		{"empty parameter", []RouteSpec{{Method: "GET", Pattern: "/x/{}"}}, "empty path parameter"},
		{"parameter twice", []RouteSpec{{Method: "GET", Pattern: "/x/{id}/{id}"}}, `parameter "id" twice`},
		{"wildcard collides", []RouteSpec{{Method: "GET", Pattern: "/x/{rest}/*"}}, `parameter "rest" twice`},
		{"wildcard mid-path", []RouteSpec{{Method: "GET", Pattern: "/x/*/y"}}, "wildcard before its end"},
		{"permission without action", []RouteSpec{{Method: "GET", Pattern: "/x", Auth: RouteAuthPermission, Resource: "x"}}, "without a resource and action"},
		{"permission without resource", []RouteSpec{{Method: "GET", Pattern: "/x", Auth: RouteAuthPermission, Action: "read"}}, "without a resource and action"},
		{"unknown auth", []RouteSpec{{Method: "GET", Pattern: "/x", Auth: RouteAuth(99)}}, "unknown auth posture 99"},
		{"same operation twice", []RouteSpec{{Method: "GET", Pattern: "/x/*"}, {Method: "GET", Pattern: "/x/{rest}"}}, "operation get /x/{rest} already defined"},
		{"same operationId", []RouteSpec{{Method: "GET", Pattern: "/a-b"}, {Method: "GET", Pattern: "/a_b"}}, `operationId "get_a_b" already used`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := OpenAPIDocument(tc.spec)
			require.Error(t, err)
			assert.Nil(t, doc)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
