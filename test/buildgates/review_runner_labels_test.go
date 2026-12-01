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
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// reviewRunnerLabels are the review runners' labels, which only
// reviewWorkflow may name.
var reviewRunnerLabels = []string{"codex", "qwen"}

// reviewWorkflow is the one workflow whose jobs may run on a review runner.
const reviewWorkflow = "code-review.yml"

// reservedRunnerLabels returns the review-only labels a runs-on node names:
// a scalar equal to the label, an expression holding it as a quoted literal,
// a label list's items, or a mapping's labels. A nil node names none.
func reservedRunnerLabels(runsOn *yaml.Node) []string {
	if runsOn == nil {
		return nil
	}
	var out []string
	switch runsOn.Kind {
	case yaml.ScalarNode:
		v := strings.TrimSpace(runsOn.Value)
		for _, l := range reviewRunnerLabels {
			named := v == l
			if strings.Contains(v, "${{") {
				named = strings.Contains(v, "'"+l+"'") || strings.Contains(v, `"`+l+`"`)
			}
			if named {
				out = append(out, l)
			}
		}
	case yaml.SequenceNode:
		for _, item := range runsOn.Content {
			if item.Kind == yaml.ScalarNode {
				out = append(out, reservedRunnerLabels(item)...)
			}
		}
	case yaml.MappingNode:
		if labels := mapValue(runsOn, "labels"); labels != nil && labels.Kind != yaml.MappingNode {
			out = append(out, reservedRunnerLabels(labels)...)
		}
	}
	return out
}

// reviewLabelProblems reports each job of the workflow file whose runs-on
// names a review-only runner label, unless the file is reviewWorkflow.
func reviewLabelProblems(file string, body []byte) []string {
	if file == reviewWorkflow {
		return nil
	}
	jobs, problem := runnerJobs(body)
	if problem != "" {
		return []string{file + ": " + problem}
	}
	var problems []string
	for _, j := range jobs {
		for _, l := range reservedRunnerLabels(j.runsOn) {
			problems = append(problems, file+": job "+j.name+" runs on the review-only runner label "+strconv.Quote(l)+"; only "+reviewWorkflow+" may name it")
		}
	}
	return problems
}

func TestWorkflowsReserveReviewRunnerLabels(t *testing.T) {
	for _, path := range workflowFiles(t) {
		for _, p := range reviewLabelProblems(filepath.Base(path), []byte(readFile(t, path))) {
			t.Error(p)
		}
	}
}

func TestReviewLabelProblems_Mutations(t *testing.T) {
	review := readFile(t, filepath.Join(workflowsDir, reviewWorkflow))
	if p := reviewLabelProblems(reviewWorkflow, []byte(review)); len(p) != 0 {
		t.Fatalf("%s under its own name has problems: %v", reviewWorkflow, p)
	}
	t.Run("code-review.yml's jobs under another name", func(t *testing.T) {
		p := reviewLabelProblems("ci.yml", []byte(review))
		for _, label := range []string{`"codex"`, `"qwen"`} {
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, "review-only runner label "+label) }) {
				t.Errorf("want a problem naming %s, got %v", label, p)
			}
		}
	})

	automerge := readFile(t, filepath.Join(workflowsDir, "automerge.yml"))
	if p := reviewLabelProblems("automerge.yml", []byte(automerge)); len(p) != 0 {
		t.Fatalf("automerge.yml itself has problems: %v", p)
	}
	for _, c := range []struct {
		name, runsOn, want string
	}{
		{"the codex label", "codex", `"codex"`},
		{"the qwen label with a hardware waiver", "qwen  " + selfHostedWaiver + "hardware: x", `"qwen"`},
		{"a label list naming qwen", "[self-hosted, linux, qwen]", `"qwen"`},
		{"a mapping whose labels name codex", "{group: review, labels: [codex]}", `"codex"`},
		{"an expression naming codex", `${{ fromJSON('["self-hosted","codex"]') }}`, `"codex"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			mutated := replaceJobRunner(t, automerge, "merge", c.runsOn)
			if mutated == automerge {
				t.Fatal("the mutation changed nothing")
			}
			p := reviewLabelProblems("automerge.yml", []byte(mutated))
			want := "automerge.yml: job merge runs on the review-only runner label " + c.want
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, want) }) {
				t.Fatalf("want a problem containing %q, got %v", want, p)
			}
		})
	}
}
