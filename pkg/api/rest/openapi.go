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
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// OpenAPIDocumentPath is the repository-relative path of the checked-in
// OpenAPI document. `make openapi` writes it from the route table
// (Routes()), and TestOpenAPIDocument_MatchesRouteTable fails CI when the
// file and the route table differ (SPEC row openapi-generated).
const OpenAPIDocumentPath = "api/openapi/quicbaas-v1.yaml"

// openAPIWildcardParam names the path parameter a chi catch-all ("*")
// segment becomes: OpenAPI has no wildcard segment, so the remainder of the
// path is one parameter, marked x-quicbaas-wildcard.
const openAPIWildcardParam = "rest"

// openAPIMethods maps each HTTP method the route table may carry onto its
// OpenAPI path-item key. A method outside this set is refused: OpenAPI
// 3.0 cannot describe it, and dropping it would let the document and the
// route table differ silently.
var openAPIMethods = map[string]string{
	"GET":     "get",
	"PUT":     "put",
	"POST":    "post",
	"DELETE":  "delete",
	"OPTIONS": "options",
	"HEAD":    "head",
	"PATCH":   "patch",
	"TRACE":   "trace",

	// LOCK and UNLOCK (the OpenTofu http state backend) have no OpenAPI
	// 3.0 operation; the path item records them under specification
	// extension keys, so the document still names every route.
	methodLock:   "x-quicbaas-lock",
	methodUnlock: "x-quicbaas-unlock",
}

type openAPIDoc struct {
	OpenAPI    string                            `yaml:"openapi"`
	Info       openAPIInfo                       `yaml:"info"`
	Servers    []openAPIServer                   `yaml:"servers"`
	Paths      map[string]map[string]openAPIOp   `yaml:"paths"`
	Components map[string]map[string]interface{} `yaml:"components"`
}

type openAPIInfo struct {
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	Version     string `yaml:"version"`
}

type openAPIServer struct {
	URL string `yaml:"url"`
}

type openAPIOp struct {
	OperationID string                `yaml:"operationId"`
	Tags        []string              `yaml:"tags"`
	Parameters  []openAPIParam        `yaml:"parameters,omitempty"`
	Security    []map[string][]string `yaml:"security"`
	Responses   map[string]openAPIRsp `yaml:"responses"`
	Auth        string                `yaml:"x-quicbaas-auth"`
	Permission  string                `yaml:"x-quicbaas-permission,omitempty"`
}

type openAPIParam struct {
	Name     string            `yaml:"name"`
	In       string            `yaml:"in"`
	Required bool              `yaml:"required"`
	Schema   map[string]string `yaml:"schema"`
	Wildcard bool              `yaml:"x-quicbaas-wildcard,omitempty"`
}

type openAPIRsp struct {
	Description string `yaml:"description"`
}

// OpenAPIDocument renders the OpenAPI 3.0 document of specs as YAML. The
// output is deterministic (paths, methods and keys sorted), so the
// checked-in document can be compared byte for byte with the route table
// it was generated from. It refuses a route it cannot describe: an unknown
// method, an unbalanced or empty path parameter, an empty or repeated query
// parameter, an auth posture it does not know, or two routes that map onto
// the same OpenAPI operation.
func OpenAPIDocument(specs []RouteSpec) ([]byte, error) {
	doc := openAPIDoc{
		OpenAPI: "3.0.3",
		Info: openAPIInfo{
			Title: "QuicBaaS REST API",
			Description: "Generated from the REST route table (pkg/api/rest Routes()) by `make openapi`; " +
				"do not edit by hand. CI fails when this document and the route table differ.",
			Version: "v1",
		},
		Servers: []openAPIServer{{URL: "/"}},
		Paths:   make(map[string]map[string]openAPIOp, len(specs)),
		Components: map[string]map[string]interface{}{
			"securitySchemes": {
				"bearerAuth": map[string]string{"type": "http", "scheme": "bearer"},
			},
		},
	}
	operationIDs := make(map[string]string, len(specs))

	for _, spec := range specs {
		route := spec.Method + " " + spec.Pattern
		method, ok := openAPIMethods[spec.Method]
		if !ok {
			return nil, fmt.Errorf("openapi: route %q: method %q has no OpenAPI operation", route, spec.Method)
		}
		path, params, err := openAPIPath(spec.Pattern)
		if err != nil {
			return nil, fmt.Errorf("openapi: route %q: %w", route, err)
		}
		for i, name := range spec.Query {
			if name == "" || slices.Contains(spec.Query[:i], name) {
				return nil, fmt.Errorf("openapi: route %q: query parameter %q is empty or named twice", route, name)
			}
			params = append(params, openAPIParam{Name: name, In: "query", Required: true,
				Schema: map[string]string{"type": "string"}})
		}
		op := openAPIOp{
			OperationID: openAPIOperationID(spec.Method, spec.Pattern),
			Tags:        []string{openAPITag(spec.Pattern)},
			Parameters:  params,
			Responses:   map[string]openAPIRsp{"default": {Description: "Response of " + route}},
		}
		switch spec.Auth {
		case RouteAuthPublic:
			op.Auth = "public"
			op.Security = []map[string][]string{}
		case RouteAuthSession:
			op.Auth = "session"
			op.Security = []map[string][]string{{"bearerAuth": {}}}
		case RouteAuthPermission:
			if spec.Resource == "" || spec.Action == "" {
				return nil, fmt.Errorf("openapi: route %q: permission route without a resource and action", route)
			}
			op.Auth = "permission"
			op.Permission = spec.Resource + ":" + spec.Action
			op.Security = []map[string][]string{{"bearerAuth": {}}}
		default:
			return nil, fmt.Errorf("openapi: route %q: unknown auth posture %d", route, spec.Auth)
		}

		item := doc.Paths[path]
		if item == nil {
			item = make(map[string]openAPIOp, 1)
			doc.Paths[path] = item
		}
		if _, dup := item[method]; dup {
			return nil, fmt.Errorf("openapi: route %q: operation %s %s already defined", route, method, path)
		}
		if prev, dup := operationIDs[op.OperationID]; dup {
			return nil, fmt.Errorf("openapi: route %q: operationId %q already used by %q", route, op.OperationID, prev)
		}
		operationIDs[op.OperationID] = route
		item[method] = op
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("openapi: encode document: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("openapi: encode document: %w", err)
	}
	return buf.Bytes(), nil
}

// openAPIPath converts a chi pattern into an OpenAPI path and its path
// parameters: "{name}" and "{name:regexp}" become "{name}" (the regexp as
// the schema pattern), and a trailing "*" becomes "{rest}".
func openAPIPath(pattern string) (string, []openAPIParam, error) {
	if !strings.HasPrefix(pattern, "/") {
		return "", nil, fmt.Errorf("pattern %q does not start with /", pattern)
	}
	var (
		out    strings.Builder
		params []openAPIParam
		seen   = map[string]bool{}
	)
	add := func(p openAPIParam) error {
		if seen[p.Name] {
			return fmt.Errorf("pattern %q names path parameter %q twice", pattern, p.Name)
		}
		seen[p.Name] = true
		params = append(params, p)
		return nil
	}
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '{':
			end := strings.IndexByte(pattern[i:], '}')
			if end < 0 {
				return "", nil, fmt.Errorf("pattern %q has an unclosed path parameter", pattern)
			}
			body := pattern[i+1 : i+end]
			name, re, _ := strings.Cut(body, ":")
			if name == "" {
				return "", nil, fmt.Errorf("pattern %q has an empty path parameter", pattern)
			}
			schema := map[string]string{"type": "string"}
			if re != "" {
				schema["pattern"] = re
			}
			if err := add(openAPIParam{Name: name, In: "path", Required: true, Schema: schema}); err != nil {
				return "", nil, err
			}
			out.WriteString("{" + name + "}")
			i += end
		case '}':
			return "", nil, fmt.Errorf("pattern %q has an unopened path parameter", pattern)
		case '*':
			if i != len(pattern)-1 {
				return "", nil, fmt.Errorf("pattern %q has a wildcard before its end", pattern)
			}
			if err := add(openAPIParam{Name: openAPIWildcardParam, In: "path", Required: true,
				Schema: map[string]string{"type": "string"}, Wildcard: true}); err != nil {
				return "", nil, err
			}
			out.WriteString("{" + openAPIWildcardParam + "}")
		default:
			out.WriteByte(c)
		}
	}
	return out.String(), params, nil
}

// openAPIOperationID derives a stable operationId from the method and
// pattern: "GET /api/v1/kms/keys/{name}" becomes "get_api_v1_kms_keys_name",
// a trailing slash "_slash" and a wildcard "_rest".
func openAPIOperationID(method, pattern string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	if strings.HasSuffix(pattern, "/") {
		pattern += "_slash"
	}
	pattern = strings.ReplaceAll(pattern, "*", "rest")
	under := true
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			if under {
				b.WriteByte('_')
				under = false
			}
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			if under {
				b.WriteByte('_')
				under = false
			}
			b.WriteByte(c + ('a' - 'A'))
		case c == ':':
			// A regexp follows the parameter name: skip to the brace.
			end := strings.IndexByte(pattern[i:], '}')
			if end > 0 {
				i += end - 1
			}
		default:
			under = true
		}
	}
	return b.String()
}

// openAPITag groups an operation by the first path segment after its
// version prefix (/api/v1/kms/... is "kms"), or by the first segment of a
// root mount (/oauth2/token is "oauth2").
func openAPITag(pattern string) string {
	rest := strings.TrimPrefix(pattern, "/")
	for _, prefix := range []string{"api/v1/", "v1/"} {
		if strings.HasPrefix(rest, prefix) {
			rest = strings.TrimPrefix(rest, prefix)
			break
		}
	}
	seg, _, _ := strings.Cut(rest, "/")
	if seg == "" || strings.ContainsAny(seg, "{*") {
		return "root"
	}
	return seg
}
