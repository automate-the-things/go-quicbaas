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

package buildgates

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// registeredMetricNames returns the series names of every metric the
// non-test code of pkg and cmd declares with a CounterOpts, GaugeOpts,
// HistogramOpts or SummaryOpts literal.
func registeredMetricNames(t *testing.T) map[string]bool {
	t.Helper()
	files := map[string][]*ast.File{} // by directory: constants resolve per package
	for _, root := range []string{"pkg", "cmd"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, root), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src := readFile(t, path)
			if !strings.Contains(src, "Opts{") && !strings.Contains(src, "const") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			files[filepath.Dir(path)] = append(files[filepath.Dir(path)], file)
			return nil
		})
		if err != nil {
			t.Fatalf("read the Go files of %s: %v", root, err)
		}
	}
	names := map[string]bool{}
	for _, pkg := range files {
		consts := stringConstants(pkg)
		for _, file := range pkg {
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				for _, series := range metricSeries(lit, consts) {
					names[series] = true
				}
				return true
			})
		}
	}
	if len(names) == 0 {
		t.Fatal("found no metric in pkg and cmd; the way metrics are declared has changed")
	}
	return names
}

// stringConstants returns the string constants a package declares.
func stringConstants(files []*ast.File) map[string]string {
	consts := map[string]string{}
	for _, file := range files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, value := range vs.Values {
					lit, ok := value.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					if s, err := strconv.Unquote(lit.Value); err == nil {
						consts[vs.Names[i].Name] = s
					}
				}
			}
		}
	}
	return consts
}

// metricSeries returns the series a metric options literal gives, or nil when
// the literal is not one or its name is not a constant.
func metricSeries(lit *ast.CompositeLit, consts map[string]string) []string {
	kind := ""
	switch typ := lit.Type.(type) {
	case *ast.Ident:
		kind = typ.Name
	case *ast.SelectorExpr:
		kind = typ.Sel.Name
	}
	if !slices.Contains([]string{"CounterOpts", "GaugeOpts", "HistogramOpts", "SummaryOpts"}, kind) {
		return nil
	}
	name := literalField(lit, "Name", consts)
	if name == "" {
		return nil
	}
	for _, field := range []string{"Subsystem", "Namespace"} {
		if part := literalField(lit, field, consts); part != "" {
			name = part + "_" + name
		}
	}
	switch kind {
	case "HistogramOpts":
		return []string{name + "_bucket", name + "_sum", name + "_count"}
	case "SummaryOpts":
		return []string{name, name + "_sum", name + "_count"}
	}
	return []string{name}
}

// literalField returns the string value of a field of a composite literal,
// given as a string literal or as a constant in consts, or "".
func literalField(lit *ast.CompositeLit, field string, consts map[string]string) string {
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != field {
			continue
		}
		switch v := kv.Value.(type) {
		case *ast.BasicLit:
			if s, err := strconv.Unquote(v.Value); err == nil {
				return s
			}
		case *ast.Ident:
			return consts[v.Name]
		}
	}
	return ""
}

var (
	// promQLNotMetrics matches the parts of a query that hold label names,
	// label values and durations.
	promQLNotMetrics = regexp.MustCompile(`"[^"]*"|\{[^}]*\}|\[[^\]]*\]|\b(by|without|on|ignoring|group_left|group_right)\s*\([^)]*\)`)
	// promQLName matches an identifier and the parenthesis that makes it a
	// function.
	promQLName = regexp.MustCompile(`[a-zA-Z_:][a-zA-Z0-9_:]*\s*\(?`)
)

// queriedMetrics returns the metric names a PromQL query reads.
func queriedMetrics(expr string) []string {
	var names []string
	for _, name := range promQLName.FindAllString(promQLNotMetrics.ReplaceAllString(expr, " "), -1) {
		name = strings.TrimSpace(name)
		if strings.HasSuffix(name, "(") || slices.Contains([]string{"and", "or", "unless", "bool", "offset", "by", "without"}, name) {
			continue
		}
		names = append(names, name)
	}
	return names
}

// dashboardQuery is one query of a dashboard and the title of its panel.
type dashboardQuery struct{ panel, expr string }

// dashboardQueries returns every query below a decoded dashboard value.
func dashboardQueries(value any, panel string) []dashboardQuery {
	var queries []dashboardQuery
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			queries = append(queries, dashboardQueries(item, panel)...)
		}
	case map[string]any:
		if title, ok := value["title"].(string); ok {
			panel = title
		}
		for key, item := range value {
			if expr, ok := item.(string); ok && key == "expr" {
				queries = append(queries, dashboardQuery{panel, expr})
				continue
			}
			queries = append(queries, dashboardQueries(item, panel)...)
		}
	}
	return queries
}

// TestDashboardsQueryRegisteredMetrics: a panel whose metric no code registers
// stays empty for ever.
func TestDashboardsQueryRegisteredMetrics(t *testing.T) {
	registered := registeredMetricNames(t)
	root := filepath.Join(repoRoot, "deployments", "grafana", "dashboards")
	dashboards := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".json" {
			return err
		}
		dashboards++
		var doc any
		if err := json.Unmarshal([]byte(readFile(t, path)), &doc); err != nil {
			t.Errorf("parse %s: %v", path, err)
			return nil
		}
		queries := dashboardQueries(doc, "")
		if len(queries) == 0 {
			t.Errorf("%s: no panel has a query", filepath.Base(path))
		}
		for _, query := range queries {
			names := queriedMetrics(query.expr)
			if len(names) == 0 {
				t.Errorf("%s: panel %q: found no metric in the query %q", filepath.Base(path), query.panel, query.expr)
			}
			for _, name := range names {
				if !registered[name] {
					t.Errorf("%s: panel %q queries %s, which no code registers", filepath.Base(path), query.panel, name)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read the dashboards: %v", err)
	}
	if dashboards == 0 {
		t.Fatalf("no dashboard in %s", root)
	}
}

func TestQueriedMetrics(t *testing.T) {
	for expr, want := range map[string][]string{
		`up`: {"up"},
		`sum by (path) (rate(http_total{code=~"5..",job="a"}[5m])) / on(path) sum(rate(http_total[$__rate_interval])) by (path)`: {"http_total", "http_total"},
		`histogram_quantile(0.99, sum(rate(h_bucket[1m])) by (le)) > bool 3`:                                                     {"h_bucket"},
	} {
		if got := queriedMetrics(expr); !slices.Equal(got, want) {
			t.Errorf("queriedMetrics(%q) = %q, want %q", expr, got, want)
		}
	}
}

func TestMetricSeries(t *testing.T) {
	consts := map[string]string{"ns": "quicbaas"}
	for src, want := range map[string][]string{
		`metrics.CounterOpts{Namespace: ns, Subsystem: "http", Name: "requests_total"}`: {"quicbaas_http_requests_total"},
		`prometheus.GaugeOpts{Name: "quicbaas_up"}`:                                     {"quicbaas_up"},
		`HistogramOpts{Namespace: "q", Name: "d"}`:                                      {"q_d_bucket", "q_d_sum", "q_d_count"},
		`GaugeOpts{Name: unknown}`:                                                      nil,
		`Options{Name: "x"}`:                                                            nil,
	} {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatalf("parse %s: %v", src, err)
		}
		if got := metricSeries(expr.(*ast.CompositeLit), consts); !slices.Equal(got, want) {
			t.Errorf("metricSeries(%s) = %q, want %q", src, got, want)
		}
	}
}
