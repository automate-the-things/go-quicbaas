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
	"strconv"
	"strings"
	"testing"
)

// workerGoVersionFloor is the lowest Go the worker image may carry: 1.27.4
// has six standard-library advisories that 1.27.5 fixes (go-quicbaas#3420).
const workerGoVersionFloor = "1.27.5"

// workerGoLabel is the label Infra reads on each host to tell which Go a
// worker runs.
const workerGoLabel = `io.quicbaas.worker.go.version="${GO_VERSION}"`

// goVersionBelow reports whether the dotted version v is below floor. A
// version that does not parse is below every floor.
func goVersionBelow(v, floor string) bool {
	parse := func(s string) ([]int, bool) {
		parts := strings.Split(s, ".")
		nums := make([]int, 0, len(parts))
		for _, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil, false
			}
			nums = append(nums, n)
		}
		return nums, true
	}
	got, ok := parse(v)
	if !ok {
		return true
	}
	want, _ := parse(floor)
	for i := range want {
		g := 0
		if i < len(got) {
			g = got[i]
		}
		if g != want[i] {
			return g < want[i]
		}
	}
	return false
}

// workerGoLabelProblems names what keeps the worker Dockerfile's final stage
// from labelling the image with the Go it was built from: the label must
// read ${GO_VERSION}, declared by an ARG in the last stage.
func workerGoLabelProblems(dockerfile string) []string {
	lastFrom := strings.LastIndex(dockerfile, "\nFROM ")
	if lastFrom < 0 {
		return []string{"the worker Dockerfile has no FROM"}
	}
	final := dockerfile[lastFrom:]
	var problems []string
	arg := strings.Index(final, "\nARG GO_VERSION\n")
	label := strings.Index(final, workerGoLabel)
	if arg < 0 {
		problems = append(problems, "the final stage declares no ARG GO_VERSION")
	}
	if label < 0 {
		problems = append(problems, "the final stage carries no "+workerGoLabel)
	}
	if arg >= 0 && label >= 0 && label < arg {
		problems = append(problems, "the go.version label comes before the final stage's ARG GO_VERSION")
	}
	return problems
}

// TestWorkerImageCarriesTheFixedGo proves the published worker image and the
// variants built from it record Go 1.27.5 or later: the toolchain pin is at
// the floor, `make build-worker-image` passes it, and the final stage labels
// the image with it.
func TestWorkerImageCarriesTheFixedGo(t *testing.T) {
	if v := toolchainGoVersion(t); goVersionBelow(v, workerGoVersionFloor) {
		t.Errorf("pkg/version/toolchain.mk pins GO_VERSION %s, below the advisory floor %s", v, workerGoVersionFloor)
	}
	makefile := readFile(t, filepath.Join(repoRoot, "Makefile"))
	start := strings.Index(makefile, "\nbuild-worker-image:")
	if start < 0 {
		t.Fatal("the Makefile has no build-worker-image target")
	}
	recipe := makefile[start:]
	if end := strings.Index(recipe[1:], "\n\n"); end >= 0 {
		recipe = recipe[:end+1]
	}
	if !strings.Contains(recipe, "--build-arg GO_VERSION=$(GO_VERSION)") {
		t.Error("make build-worker-image does not pass --build-arg GO_VERSION=$(GO_VERSION)")
	}
	dockerfile := readFile(t, filepath.Join(repoRoot, "deployments", "agents", "software-factory-worker", "Dockerfile"))
	for _, p := range workerGoLabelProblems(dockerfile) {
		t.Error(p)
	}
}

func TestGoVersionBelow(t *testing.T) {
	for v, want := range map[string]bool{
		"1.27.4": true, "1.27.5": false, "1.27.6": false, "1.28": false,
		"1.26.9": true, "1.27": true, "2.0.0": false, "1.27.x": true, "": true,
	} {
		if got := goVersionBelow(v, workerGoVersionFloor); got != want {
			t.Errorf("goVersionBelow(%q, %q) = %v, want %v", v, workerGoVersionFloor, got, want)
		}
	}
}

func TestWorkerGoLabelProblems_Mutations(t *testing.T) {
	good := "FROM a AS b\nARG GO_VERSION\nFROM debian\nARG GO_VERSION\nLABEL " + workerGoLabel + "\n"
	if p := workerGoLabelProblems(good); len(p) != 0 {
		t.Fatalf("a good final stage reported %v", p)
	}
	for name, df := range map[string]string{
		"no FROM":                "ARG GO_VERSION\nLABEL " + workerGoLabel + "\n",
		"ARG only in an earlier": "FROM a\nARG GO_VERSION\nFROM debian\nLABEL " + workerGoLabel + "\n",
		"a literal version":      "FROM debian\nARG GO_VERSION\nLABEL io.quicbaas.worker.go.version=\"1.27.4\"\n",
		"label before the ARG":   "FROM debian\nLABEL " + workerGoLabel + "\nARG GO_VERSION\n",
		"label in an earlier":    "FROM a\nLABEL " + workerGoLabel + "\nFROM debian\nARG GO_VERSION\n",
	} {
		if p := workerGoLabelProblems(df); len(p) == 0 {
			t.Errorf("%s: no problem reported", name)
		}
	}
}
