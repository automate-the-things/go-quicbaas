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
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3571: every release carries the API protos and the go-qrdb protos they
// import as one tarball, packed by make proto-publish.

// protoReleaseWorkflow reads the step env that releaseStep leaves out.
type protoReleaseWorkflow struct {
	Jobs map[string]struct {
		Steps []struct {
			Run string            `yaml:"run"`
			Env map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// masterChecksumsCoverProtos reports whether the script that writes the
// master checksums joins every .sha256 file, or names the proto artifact's.
func masterChecksumsCoverProtos(run string) bool {
	return strings.Contains(run, "./*.sha256") ||
		strings.Contains(run, "go-quicbaas-protos-${VERSION}.tgz.sha256")
}

// releaseProtoProblems lists what keeps the release workflow from publishing
// the proto artifact.
func releaseProtoProblems(raw []byte) []string {
	var wf releaseWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return []string{"parse: " + err.Error()}
	}
	var envs protoReleaseWorkflow
	if err := yaml.Unmarshal(raw, &envs); err != nil {
		return []string{"parse step env: " + err.Error()}
	}
	job, ok := wf.Jobs["build-protos"]
	if !ok {
		return []string{"no build-protos job"}
	}
	var problems []string
	add := func(p string) { problems = append(problems, p) }

	if !slices.Contains(jobNeeds(job), "create-release") {
		add("build-protos does not need create-release")
	}

	// The first step that runs each command, or -1.
	install, download, publish := -1, -1, -1
	versioned := false
	for i, st := range envs.Jobs["build-protos"].Steps {
		if install < 0 && strings.Contains(st.Run, "make install-proto-tools") {
			install = i
		}
		if download < 0 && strings.Contains(st.Run, "go mod download github.com/jeremyhahn/go-qrdb") {
			download = i
		}
		if strings.Contains(st.Run, "make proto-publish") {
			if publish < 0 {
				publish = i
			}
			versioned = versioned || st.Env["PROTO_PUBLISH_VERSION"] == releaseVersion
		}
	}
	if install < 0 || install >= publish {
		add("build-protos does not install the pinned protoc")
	}
	if download < 0 || download >= publish {
		add("build-protos does not download go-qrdb before proto-publish")
	}
	if !versioned {
		add("build-protos does not run make proto-publish for the release version")
	}

	tarball := "go-quicbaas-protos-" + releaseVersion + ".tgz"
	uploads := uploadedFiles(job)
	for _, f := range []string{tarball, tarball + ".sha256"} {
		if !slices.Contains(uploads, f) {
			add("build-protos does not upload " + f)
		}
	}

	for _, name := range []string{"create-checksums", "announce-release"} {
		if !slices.Contains(jobNeeds(wf.Jobs[name]), "build-protos") {
			add(name + " does not need build-protos")
		}
	}

	covered := false
	for _, st := range wf.Jobs["create-checksums"].Steps {
		if st.Name == "Create master checksums file" {
			covered = covered || masterChecksumsCoverProtos(st.Run)
		}
	}
	if !covered {
		add("the master checksums leave out the proto artifact")
	}
	return problems
}

func TestReleasePublishesTheProtoArtifact(t *testing.T) {
	for _, p := range releaseProtoProblems(readRelease(t)) {
		t.Error(p)
	}
}

func TestReleaseProtoProblemsCatchesRegressions(t *testing.T) {
	raw := string(readRelease(t))
	mutations := []struct {
		name, old, new, want string
	}{
		{"no job", "  build-protos:\n", "  build-other:\n", "no build-protos job"},
		{"no pinned protoc", "make install-proto-tools", "true", "does not install the pinned protoc"},
		{"no go-qrdb download", "go mod download github.com/jeremyhahn/go-qrdb", "true", "does not download go-qrdb"},
		{"no proto-publish", "make proto-publish", "true", "does not run make proto-publish"},
		{"no release version", "          PROTO_PUBLISH_VERSION: ${{ needs.create-release.outputs.version }}\n", "", "for the release version"},
		{"no checksum upload", "            go-quicbaas-protos-${{ needs.create-release.outputs.version }}.tgz.sha256\n", "", ".tgz.sha256"},
		{"checksums do not wait", ", build-protos]", "]", "create-checksums does not need build-protos"},
		{"announcement does not wait", ", build-protos, build-docker,", ", build-docker,", "announce-release does not need build-protos"},
	}
	for _, m := range mutations {
		t.Run(m.name, func(t *testing.T) {
			if !strings.Contains(raw, m.old) {
				t.Fatalf("release.yml does not contain %q", m.old)
			}
			var hit bool
			for _, p := range releaseProtoProblems([]byte(strings.Replace(raw, m.old, m.new, 1))) {
				hit = hit || strings.Contains(p, m.want)
			}
			if !hit {
				t.Errorf("mutation not caught: want a problem containing %q", m.want)
			}
		})
	}
}

func TestMasterChecksumsCoverProtos(t *testing.T) {
	for _, tc := range []struct {
		name, run string
		want      bool
	}{
		{"joins every file", `cat ./*.sha256 > ../checksums.txt`, true},
		{"names the proto artifact", `files=("go-quicbaas-sdk-${VERSION}.tgz.sha256" "go-quicbaas-protos-${VERSION}.tgz.sha256")`, true},
		{"names only the SDK", `files=("go-quicbaas-sdk-${VERSION}.tgz.sha256")`, false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := masterChecksumsCoverProtos(tc.run); got != tc.want {
				t.Errorf("masterChecksumsCoverProtos(%q) = %v, want %v", tc.run, got, tc.want)
			}
		})
	}
}
