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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// floorLoop opens the recipes' loop over GO_TOOL_DEPENDENCY_FLOORS.
const floorLoop = "for floor "

// floorBuildProblems names each Go tool a recipe builds after raising
// GO_TOOL_DEPENDENCY_FLOORS without resolving the tool again in between. A
// raised module can import a module go.sum does not have yet, which `go build`
// refuses (#3965: grpc v1.86.0 raised otel, which imports otel/log).
func floorBuildProblems(recipe string, tools []string) []string {
	var problems []string
	for _, tool := range tools {
		first := strings.Index(recipe, tool+"@")
		if first < 0 {
			problems = append(problems, tool+" is never resolved at its pin")
			continue
		}
		rest := recipe[first:]
		loop := strings.Index(rest, floorLoop)
		if loop < 0 {
			problems = append(problems, tool+" is built with no floors")
			continue
		}
		rest = rest[loop:]
		build := strings.Index(rest, "go build ")
		if build < 0 {
			problems = append(problems, tool+" is not built after its floors")
			continue
		}
		if !strings.Contains(rest[:build], tool+"@") {
			problems = append(problems, tool+" is not resolved again between its floors and go build")
		}
	}
	return problems
}

func TestFloorBuilds_ResolveTheToolAgain(t *testing.T) {
	const (
		gosec = "github.com/securego/gosec/v2/cmd/gosec"
		trivy = "github.com/aquasecurity/trivy/cmd/trivy"
	)
	for file, tools := range map[string][]string{
		"Makefile":                             {gosec},
		"build/docker/devcontainer/Dockerfile": {gosec, trivy},
		// build_with_floors takes the tool's package as its second argument.
		"deployments/agents/software-factory-worker/Dockerfile":                           {`go get "$2`},
		"deployments/agents/software-factory-worker/variants/trusted-firmware.Dockerfile": {trivy},
	} {
		t.Run(file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(file)))
			if err != nil {
				t.Fatal(err)
			}
			for _, problem := range floorBuildProblems(string(data), tools) {
				t.Errorf("%s: %s", file, problem)
			}
		})
	}
}

func TestFloorBuildProblems_NamesEachBrokenRecipe(t *testing.T) {
	const loop = "for floor in $F; do go get $floor; done; "
	for name, tc := range map[string]struct{ recipe, want string }{
		"resolved again":  {"go get tool@v1; " + loop + "go get tool@v1; go build tool", ""},
		"not again":       {"go get tool@v1; " + loop + "go build tool", "not resolved again"},
		"again too late":  {"go get tool@v1; " + loop + "go build tool; go get tool@v1", "not resolved again"},
		"never resolved":  {loop + "go build tool", "never resolved"},
		"no floors":       {"go get tool@v1; go build tool", "no floors"},
		"no build at all": {"go get tool@v1; " + loop, "not built"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(floorBuildProblems(tc.recipe, []string{"tool"}), "\n")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}
