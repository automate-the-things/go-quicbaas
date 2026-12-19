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
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// protectedStems are the workflows that merge, gate a merge or publish the
// images CI runs on: the review guard must always send a change to them to
// a review round.
var protectedStems = []string{"code-review", "automerge", "ci", "release", "nightly", "worker-image", "worker-image-variants", "toolchain-image", "agent-images"}

var (
	protectedListRe  = regexp.MustCompile(`(?m)^\s*PROTECTED = \[([^\]]*)\]`)
	protectedWordsRe = regexp.MustCompile(`(?m)^\s*PROTECTED_WORDS = \(([^)]*)\)`)
	quotedRe         = regexp.MustCompile(`"([^"]*)"`)
)

// writeScopes are the permission scopes whose write grant lets a workflow
// merge, gate a merge or publish.
var writeScopes = []string{"contents", "pull-requests", "actions", "packages", "checks", "statuses"}

// guardProtected reads the PROTECTED list and PROTECTED_WORDS out of the
// review guard's script.
func guardProtected(body string) (list, words []string, err error) {
	for _, x := range []struct {
		re  *regexp.Regexp
		dst *[]string
		of  string
	}{{protectedListRe, &list, "PROTECTED"}, {protectedWordsRe, &words, "PROTECTED_WORDS"}} {
		// code-review v5.14.0 holds each list twice, in the scope job and in
		// the codex job; the copies must be equal, or one job guards less.
		m := x.re.FindAllStringSubmatch(body, -1)
		if len(m) != 1 && len(m) != 2 {
			return nil, nil, fmt.Errorf("code-review.yml holds %s %d times, want once or twice (the scope and codex jobs' copies)", x.of, len(m))
		}
		var copies [][]string
		for _, c := range m {
			var items []string
			for _, q := range quotedRe.FindAllStringSubmatch(c[1], -1) {
				items = append(items, strings.ToLower(q[1]))
			}
			copies = append(copies, items)
		}
		if len(copies) == 2 && !slices.Equal(copies[0], copies[1]) {
			return nil, nil, fmt.Errorf("code-review.yml's two %s copies differ: %q and %q", x.of, copies[0], copies[1])
		}
		*x.dst = copies[0]
	}
	return list, words, nil
}

// guardCovers is the guard's own match: the exact stem, or a stem holding a
// protected word.
func guardCovers(stem string, list, words []string) bool {
	stem = strings.ToLower(stem)
	for _, s := range list {
		if s == stem {
			return true
		}
	}
	for _, w := range words {
		if strings.Contains(stem, w) {
			return true
		}
	}
	return false
}

// grantsWrite reports a permissions node that grants write on a scope of
// writeScopes.
func grantsWrite(perm *yaml.Node) bool {
	if perm == nil {
		return false
	}
	if perm.Kind == yaml.ScalarNode {
		return perm.Value == "write-all"
	}
	for _, s := range writeScopes {
		if v := mapValue(perm, s); v != nil && v.Value == "write" {
			return true
		}
	}
	return false
}

// workflowNeedsProtection names why a workflow must be protected, or "".
func workflowNeedsProtection(body []byte) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	if len(doc.Content) == 0 {
		return "", nil
	}
	if grantsWrite(mapValue(doc.Content[0], "permissions")) {
		return "its permissions grant write", nil
	}
	jobs := mapValue(doc.Content[0], "jobs")
	if jobs == nil {
		return "", nil
	}
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		job := jobs.Content[i+1]
		if grantsWrite(mapValue(job, "permissions")) {
			return "job " + jobs.Content[i].Value + "'s permissions grant write", nil
		}
		if n := mapValue(job, "name"); n != nil {
			for _, gate := range []string{"CI Gate", codexGateName} {
				if strings.Contains(n.Value, gate) {
					return "job " + jobs.Content[i].Value + " is " + gate, nil
				}
			}
		}
	}
	return "", nil
}

// protectedProblems lists every workflow the guard leaves unprotected.
// review is code-review.yml's text; workflows maps a file name in
// .github/workflows to its text.
func protectedProblems(review string, workflows map[string][]byte) []string {
	list, words, err := guardProtected(review)
	if err != nil {
		return []string{err.Error()}
	}
	var problems []string
	for _, s := range protectedStems {
		if !guardCovers(s, list, words) {
			problems = append(problems, fmt.Sprintf(".github/workflows/%s.yml: the review guard does not protect it", s))
		}
	}
	names := make([]string, 0, len(workflows))
	for n := range workflows {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		why, err := workflowNeedsProtection(workflows[n])
		if err != nil {
			problems = append(problems, fmt.Sprintf(".github/workflows/%s: parse: %v", n, err))
			continue
		}
		stem := strings.TrimSuffix(strings.TrimSuffix(n, ".yml"), ".yaml")
		if why != "" && !guardCovers(stem, list, words) {
			problems = append(problems, fmt.Sprintf(".github/workflows/%s: %s, but the review guard does not protect it", n, why))
		}
	}
	return problems
}

// repoWorkflows reads every workflow file in .github/workflows.
func repoWorkflows(t *testing.T) map[string][]byte {
	t.Helper()
	dir := filepath.Join(repoRoot, ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range entries {
		if e.IsDir() || !(strings.HasSuffix(e.Name(), ".yml") || strings.HasSuffix(e.Name(), ".yaml")) {
			continue
		}
		out[e.Name()] = []byte(readFile(t, filepath.Join(dir, e.Name())))
	}
	return out
}

func TestCodeReviewProtectedWorkflows(t *testing.T) {
	review := readFile(t, codeReviewWorkflowPath)
	workflows := repoWorkflows(t)
	if p := protectedProblems(review, workflows); len(p) > 0 {
		t.Errorf("the review guard leaves workflows unprotected:\n%s", strings.Join(p, "\n"))
	}

	t.Run("mutations", func(t *testing.T) {
		line := protectedListRe.FindString(review)
		for name, c := range map[string]struct{ drop, want string }{
			"worker-image dropped": {`"worker-image", `, "worker-image.yml"},
			"agent-images dropped": {`"agent-images"`, "agent-images.yml"},
			"ci dropped":           {`"ci", `, "ci.yml"},
		} {
			t.Run(name, func(t *testing.T) {
				if strings.Count(line, c.drop) != 1 {
					t.Fatalf("PROTECTED %q holds %q %d times, want once", line, c.drop, strings.Count(line, c.drop))
				}
				// Dropped from every copy (v5.14.0 holds two equal ones).
				mutated := strings.ReplaceAll(review, line, strings.Replace(line, c.drop, "", 1))
				p := strings.Join(protectedProblems(mutated, workflows), "\n")
				if !strings.Contains(p, ".github/workflows/"+c.want) {
					t.Errorf("problems %q do not name %s", p, c.want)
				}
			})
		}
		// v5.14.0: the scope job's and the codex job's copies must not differ.
		t.Run("one copy differs", func(t *testing.T) {
			if n := len(protectedListRe.FindAllString(review, -1)); n != 2 || strings.Count(review, line) != 2 {
				t.Fatalf("code-review.yml holds PROTECTED %d times (the first copy verbatim %d times), want two equal copies", n, strings.Count(review, line))
			}
			mutated := strings.Replace(review, line, strings.Replace(line, `"ci", `, "", 1), 1)
			p := strings.Join(protectedProblems(mutated, workflows), "\n")
			if !strings.Contains(p, "two PROTECTED copies differ") {
				t.Errorf("problems %q do not report the differing copies", p)
			}
		})
	})
}

var configOnlyExcludeRe = regexp.MustCompile(`(?m)^\s*CONFIG_ONLY_EXCLUDE: '([^']*)'\s*$`)

// grantsPackagesWrite reports a permissions node that grants packages: write.
func grantsPackagesWrite(perm *yaml.Node) bool {
	if perm == nil {
		return false
	}
	if perm.Kind == yaml.ScalarNode {
		return perm.Value == "write-all"
	}
	v := mapValue(perm, "packages")
	return v != nil && v.Value == "write"
}

// publishesPackages reports a workflow whose top-level or job permissions
// grant packages: write.
func publishesPackages(body []byte) (bool, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return false, err
	}
	if len(doc.Content) == 0 {
		return false, nil
	}
	if grantsPackagesWrite(mapValue(doc.Content[0], "permissions")) {
		return true, nil
	}
	jobs := mapValue(doc.Content[0], "jobs")
	if jobs == nil {
		return false, nil
	}
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		if grantsPackagesWrite(mapValue(jobs.Content[i+1], "permissions")) {
			return true, nil
		}
	}
	return false, nil
}

// configOnlyExcludeProblems lists every image publisher the config-only
// exemption would cover: CONFIG_ONLY_EXCLUDE must match each workflow that
// grants packages: write, or a config-only change to it skips the review round.
func configOnlyExcludeProblems(review string, workflows map[string][]byte) []string {
	m := configOnlyExcludeRe.FindAllStringSubmatch(review, -1)
	if len(m) != 1 {
		return []string{fmt.Sprintf("code-review.yml holds CONFIG_ONLY_EXCLUDE %d times, want once", len(m))}
	}
	re, err := regexp.Compile("(?i)" + m[0][1])
	if err != nil {
		return []string{fmt.Sprintf("CONFIG_ONLY_EXCLUDE does not compile: %v", err)}
	}
	names := make([]string, 0, len(workflows))
	for n := range workflows {
		names = append(names, n)
	}
	sort.Strings(names)
	var problems []string
	for _, n := range names {
		pub, err := publishesPackages(workflows[n])
		if err != nil {
			problems = append(problems, fmt.Sprintf(".github/workflows/%s: parse: %v", n, err))
			continue
		}
		if pub && !re.MatchString(".github/workflows/"+n) {
			problems = append(problems, fmt.Sprintf(".github/workflows/%s: grants packages: write, but CONFIG_ONLY_EXCLUDE does not exclude it", n))
		}
	}
	return problems
}

func TestCodeReviewConfigOnlyExcludesPublishers(t *testing.T) {
	review := readFile(t, codeReviewWorkflowPath)
	workflows := repoWorkflows(t)
	if p := configOnlyExcludeProblems(review, workflows); len(p) > 0 {
		t.Errorf("the config-only exemption covers image publishers:\n%s", strings.Join(p, "\n"))
	}

	t.Run("mutations", func(t *testing.T) {
		line := configOnlyExcludeRe.FindString(review)
		for name, c := range map[string]struct{ drop, want string }{
			"agent-images dropped":    {"|agent-images", "agent-images.yml"},
			"toolchain-image dropped": {"|toolchain-image", "toolchain-image.yml"},
		} {
			t.Run(name, func(t *testing.T) {
				if strings.Count(line, c.drop) != 1 {
					t.Fatalf("CONFIG_ONLY_EXCLUDE %q holds %q %d times, want once", line, c.drop, strings.Count(line, c.drop))
				}
				mutated := strings.Replace(review, line, strings.Replace(line, c.drop, "", 1), 1)
				p := strings.Join(configOnlyExcludeProblems(mutated, workflows), "\n")
				if !strings.Contains(p, ".github/workflows/"+c.want) {
					t.Errorf("problems %q do not name %s", p, c.want)
				}
			})
		}
	})
}
