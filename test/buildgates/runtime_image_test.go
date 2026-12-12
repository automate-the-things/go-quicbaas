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
	"strings"
	"testing"
)

// TestRuntimeImageCarriesDockerCLIAndGit: the Dockerfile's runtime stage
// installs the docker CLI and git, which the daemon needs to run worker and
// train containers, and the image build runs both.
func TestRuntimeImageCarriesDockerCLIAndGit(t *testing.T) {
	dockerfile := readRepoFile(t, "Dockerfile")
	from := strings.LastIndex(dockerfile, "\nFROM ")
	if from == -1 {
		t.Fatal("Dockerfile has no FROM line for its runtime stage")
	}
	stage := dockerfile[from:]
	install := strings.Index(stage, "docker-cli git")
	dockerSmoke := strings.Index(stage, "docker --version")
	gitSmoke := strings.Index(stage, "git --version")
	if install < 0 {
		t.Fatalf("the runtime stage does not install docker-cli git")
	}
	if dockerSmoke < install {
		t.Errorf("the runtime stage does not run docker --version after installing the docker CLI")
	}
	if gitSmoke < install {
		t.Errorf("the runtime stage does not run git --version after installing git")
	}
}
