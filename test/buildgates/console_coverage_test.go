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
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The console coverage matrix, docs/desktop-gui/coverage.md, lists every
// method of the TypeScript SDK's Client against the console sources that
// call it. These tests hold it to the SDK and to the console.

var (
	clientFamilyRe   = regexp.MustCompile(`(?m)^\s*readonly (\w+)\??: (\w+);`)
	ifaceMethodRe    = regexp.MustCompile(`(?m)^  (?:readonly )?(\w+)\??(?:<[^>]*>)?\s*\(`)
	ifaceSubClientRe = regexp.MustCompile(`(?m)^  readonly (\w+): (\w+Client);`)
	matrixFamilyRe   = regexp.MustCompile("^### `([\\w.]+)`$")
	matrixRowRe      = regexp.MustCompile("^\\| `(\\w+)` \\| (.+) \\|$")
	matrixSummaryRe  = regexp.MustCompile("^\\| `([\\w.]+)` \\| (\\d+) \\| (\\d+) \\|$")
	matrixTotalRe    = regexp.MustCompile(`^\| Total \| (\d+) \| (\d+) \|$`)
	matrixSourceRe   = regexp.MustCompile("`([^`]+)`")
)

// sdkInterfaceBody returns the body of the exported interface name, from
// the SDK source that declares it.
func sdkInterfaceBody(t *testing.T, sources map[string]string, name string) string {
	t.Helper()
	head := "export interface " + name
	for _, src := range sources {
		for from := 0; ; {
			i := strings.Index(src[from:], head)
			if i == -1 {
				break
			}
			i += from
			rest := src[i+len(head):]
			if rest != "" && (rest[0] == ' ' || rest[0] == '{') {
				open := strings.Index(rest, "{\n")
				end := strings.Index(rest[open:], "\n}")
				if open == -1 || end == -1 {
					t.Fatalf("interface %s has no body", name)
				}
				return rest[open+2 : open+end+1]
			}
			from = i + len(head)
		}
	}
	t.Fatalf("no SDK source declares interface %s", name)
	return ""
}

// sdkClientMethods returns the methods of each family of the SDK's Client,
// keyed by family. A family whose interface holds sub-clients and no methods
// (ssh) is listed as one family per sub-client ("ssh.keys").
func sdkClientMethods(t *testing.T) map[string][]string {
	t.Helper()
	dir := filepath.Join(repoRoot, "sdk", "typescript", "src")
	paths, err := filepath.Glob(filepath.Join(dir, "*.ts"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("list the SDK sources in %s: %v", dir, err)
	}
	sources := make(map[string]string, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		sources[p] = string(b)
	}

	methods := map[string][]string{}
	for _, fam := range clientFamilyRe.FindAllStringSubmatch(sdkInterfaceBody(t, sources, "Client"), -1) {
		body := sdkInterfaceBody(t, sources, fam[2])
		for _, m := range ifaceMethodRe.FindAllStringSubmatch(body, -1) {
			methods[fam[1]] = append(methods[fam[1]], m[1])
		}
		if len(methods[fam[1]]) > 0 {
			continue
		}
		for _, sub := range ifaceSubClientRe.FindAllStringSubmatch(body, -1) {
			key := fam[1] + "." + sub[1]
			for _, m := range ifaceMethodRe.FindAllStringSubmatch(sdkInterfaceBody(t, sources, sub[2]), -1) {
				methods[key] = append(methods[key], m[1])
			}
		}
	}
	if len(methods) == 0 {
		t.Fatal("found no families on the SDK's Client")
	}
	return methods
}

type coverageMatrix struct {
	rows    map[string]map[string][]string // family -> method -> console sources
	summary map[string][2]int              // family -> methods, in the console
	total   [2]int
}

func readCoverageMatrix(t *testing.T) coverageMatrix {
	t.Helper()
	cm := coverageMatrix{rows: map[string]map[string][]string{}, summary: map[string][2]int{}}
	family := ""
	for _, line := range strings.Split(readRepoFile(t, "docs", "desktop-gui", "coverage.md"), "\n") {
		if m := matrixFamilyRe.FindStringSubmatch(line); m != nil {
			family = m[1]
			if _, dup := cm.rows[family]; dup {
				t.Errorf("coverage.md lists family %s twice", family)
			}
			cm.rows[family] = map[string][]string{}
			continue
		}
		if family == "" {
			if m := matrixSummaryRe.FindStringSubmatch(line); m != nil {
				n, _ := strconv.Atoi(m[2])
				c, _ := strconv.Atoi(m[3])
				cm.summary[m[1]] = [2]int{n, c}
			} else if m := matrixTotalRe.FindStringSubmatch(line); m != nil {
				cm.total[0], _ = strconv.Atoi(m[1])
				cm.total[1], _ = strconv.Atoi(m[2])
			}
			continue
		}
		m := matrixRowRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if _, dup := cm.rows[family][m[1]]; dup {
			t.Errorf("coverage.md lists %s.%s twice", family, m[1])
		}
		var srcs []string
		if m[2] != "—" {
			for _, s := range matrixSourceRe.FindAllStringSubmatch(m[2], -1) {
				srcs = append(srcs, s[1])
			}
			if len(srcs) == 0 {
				t.Errorf("coverage.md row %s.%s names no source and is not —", family, m[1])
			}
		}
		cm.rows[family][m[1]] = srcs
	}
	return cm
}

// TestConsoleCoverageMatrixListsTheSDKClient holds that the matrix lists
// each family and method of the SDK's Client, and nothing else.
func TestConsoleCoverageMatrixListsTheSDKClient(t *testing.T) {
	sdk := sdkClientMethods(t)
	cm := readCoverageMatrix(t)

	for fam, ms := range sdk {
		rows, ok := cm.rows[fam]
		if !ok {
			t.Errorf("coverage.md has no section for the SDK family %s", fam)
			continue
		}
		for _, m := range ms {
			if _, ok := rows[m]; !ok {
				t.Errorf("coverage.md has no row for %s.%s", fam, m)
			}
		}
	}
	for fam, rows := range cm.rows {
		want := map[string]bool{}
		for _, m := range sdk[fam] {
			want[m] = true
		}
		if _, ok := sdk[fam]; !ok {
			t.Errorf("coverage.md lists family %s, which the SDK's Client does not have", fam)
			continue
		}
		for m := range rows {
			if !want[m] {
				t.Errorf("coverage.md lists %s.%s, which the SDK does not have", fam, m)
			}
		}
	}

	var total [2]int
	for fam, rows := range cm.rows {
		covered := 0
		for _, srcs := range rows {
			if len(srcs) > 0 {
				covered++
			}
		}
		if got, want := cm.summary[fam], [2]int{len(rows), covered}; got != want {
			t.Errorf("coverage.md summary for %s says %d methods, %d in the console; its rows say %d, %d",
				fam, got[0], got[1], want[0], want[1])
		}
		total[0] += len(rows)
		total[1] += covered
	}
	if len(cm.summary) != len(cm.rows) {
		t.Errorf("coverage.md summary lists %d families; the matrix has %d", len(cm.summary), len(cm.rows))
	}
	if cm.total != total {
		t.Errorf("coverage.md total says %v; the rows say %v", cm.total, total)
	}
}

// TestConsoleCoverageMatrixMatchesTheConsole holds that each source a row
// names calls the method, and that no row marked — has a direct
// client.<family>.<method>( call anywhere in the console.
func TestConsoleCoverageMatrixMatchesTheConsole(t *testing.T) {
	srcDir := filepath.Join(repoRoot, "cmd", "quicbaas", "frontend", "src")
	console := map[string]string{}
	err := filepath.WalkDir(srcDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !(strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".svelte")) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		console[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("read the console sources: %v", err)
	}

	cm := readCoverageMatrix(t)
	fams := make([]string, 0, len(cm.rows))
	for fam := range cm.rows {
		fams = append(fams, fam)
	}
	sort.Strings(fams)
	for _, fam := range fams {
		chain := strings.ReplaceAll(regexp.QuoteMeta(fam), `\.`, `\??\.`)
		for m, srcs := range cm.rows[fam] {
			call := regexp.MustCompile(`\.` + m + `\(`)
			for _, src := range srcs {
				body, ok := console[src]
				if !ok {
					t.Errorf("coverage.md row %s.%s names %s, which is not a console source", fam, m, src)
					continue
				}
				if !call.MatchString(body) {
					t.Errorf("coverage.md row %s.%s names %s, which does not call %s(", fam, m, src, m)
				}
			}
			if len(srcs) > 0 {
				continue
			}
			direct := regexp.MustCompile(`\b` + chain + `\??\.` + m + `\(`)
			for src, body := range console {
				if direct.MatchString(body) {
					t.Errorf("coverage.md marks %s.%s —, but %s calls it", fam, m, src)
				}
			}
		}
	}
}
