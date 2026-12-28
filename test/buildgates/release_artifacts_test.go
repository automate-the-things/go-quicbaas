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
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #2614: every binary of a release is built with the same tags, the checksum
// manifest is complete or the release fails, and the standard and the FIPS
// image never share a tag.

// artifactStep is a release step with the environment its script reads.
type artifactStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Env  map[string]string `yaml:"env"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

type artifactJob struct {
	Strategy struct {
		Matrix map[string]yaml.Node `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []artifactStep `yaml:"steps"`
}

func artifactJobs(t *testing.T) map[string]artifactJob {
	t.Helper()
	var wf struct {
		Jobs map[string]artifactJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readRelease(t), &wf); err != nil {
		t.Fatal(err)
	}
	return wf.Jobs
}

func artifactStepNamed(t *testing.T, jobs map[string]artifactJob, job, step string) artifactStep {
	t.Helper()
	for _, st := range jobs[job].Steps {
		if st.Name == step {
			return st
		}
	}
	t.Fatalf("release.yml job %s has no step %q", job, step)
	return artifactStep{}
}

var (
	goBuildLineRe = regexp.MustCompile(`(?m)^[^#\n]*\bgo build\b[^\n]*$`)
	goBuildTagsRe = regexp.MustCompile(`\s-tags[ =]["']?([A-Za-z0-9_,]+)`)
)

// goBuildTagSets returns the -tags value of every go build command of a job,
// "" for a command that has none.
func goBuildTagSets(job artifactJob) []string {
	var sets []string
	for _, st := range job.Steps {
		for _, line := range goBuildLineRe.FindAllString(st.Run, -1) {
			tags := ""
			if m := goBuildTagsRe.FindStringSubmatch(line); m != nil {
				tags = m[1]
			}
			sets = append(sets, tags)
		}
	}
	return sets
}

func TestReleaseBinariesShareTheirBuildTags(t *testing.T) {
	jobs := artifactJobs(t)
	for _, job := range []string{"build-binaries", "build-darwin-binaries"} {
		sets := goBuildTagSets(jobs[job])
		if len(sets) != 2 {
			t.Errorf("job %s has %d go build commands, want 2 (quicbaasd and quicbaas)", job, len(sets))
		}
		for i, tags := range sets {
			if tags != "gms_pure_go" {
				t.Errorf("job %s: go build command %d has -tags %q, want %q", job, i+1, tags, "gms_pure_go")
			}
		}
	}
}

// checksumUploads returns every .sha256 file the build jobs upload for
// version, with each matrix entry filled in.
func checksumUploads(t *testing.T, jobs map[string]artifactJob, version string) []string {
	t.Helper()
	const fipsSuffix = "${{ matrix.variant == 'fips' && '-fips' || '' }}"
	var files []string
	for _, name := range []string{"build-binaries", "build-darwin-binaries", "build-sdk", "build-protos"} {
		job, ok := jobs[name]
		if !ok {
			t.Fatalf("release.yml has no job %s", name)
		}
		type entry struct {
			Arch    string `yaml:"arch"`
			Variant string `yaml:"variant"`
		}
		var entries []entry
		if node, ok := job.Strategy.Matrix["include"]; ok {
			if err := node.Decode(&entries); err != nil {
				t.Fatal(err)
			}
		}
		if node, ok := job.Strategy.Matrix["arch"]; ok {
			var arches []string
			if err := node.Decode(&arches); err != nil {
				t.Fatal(err)
			}
			for _, a := range arches {
				entries = append(entries, entry{Arch: a})
			}
		}
		if len(entries) == 0 {
			entries = []entry{{}}
		}
		for _, st := range job.Steps {
			if !strings.HasPrefix(st.Uses, "softprops/action-gh-release@") {
				continue
			}
			for _, line := range strings.Split(st.With["files"], "\n") {
				line = strings.TrimSpace(line)
				if !strings.HasSuffix(line, ".sha256") {
					continue
				}
				for _, e := range entries {
					suffix := ""
					if e.Variant == "fips" {
						suffix = "-fips"
					}
					f := strings.NewReplacer(
						releaseVersion, version,
						"${{ matrix.arch }}", e.Arch,
						fipsSuffix, suffix,
					).Replace(line)
					if strings.Contains(f, "${{") {
						t.Fatalf("job %s uploads %q: this test cannot fill in %q", name, line, f)
					}
					files = append(files, f)
				}
			}
		}
	}
	slices.Sort(files)
	return files
}

// fakeReleaseGH stands in for gh: it copies the release's files into the
// directory after --dir, or fails as gh does when RELEASE_FILES is empty.
const fakeReleaseGH = `#!/bin/sh
[ -n "$RELEASE_FILES" ] || { echo "no assets match the file pattern" >&2; exit 1; }
dir=
while [ $# -gt 0 ]; do
  if [ "$1" = "--dir" ]; then dir=$2; fi
  shift
done
[ -n "$dir" ] || { echo "no --dir" >&2; exit 2; }
mkdir -p "$dir" && cp "$RELEASE_FILES"/*.sha256 "$dir"/
`

// runChecksumSteps runs the two scripts of create-checksums in order, as the
// runner does, and returns the manifest. published is "" for a release whose
// files cannot be downloaded.
func runChecksumSteps(t *testing.T, version, published string) (string, error) {
	t.Helper()
	work, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeReleaseGH), 0o700); err != nil { // #nosec G306 -- the stand-in has to be executable
		t.Fatal(err)
	}
	jobs := artifactJobs(t)
	for _, name := range []string{"Download release assets", "Create master checksums file"} {
		st := artifactStepNamed(t, jobs, "create-checksums", name)
		if strings.Contains(st.Run, "${{") {
			t.Fatalf("step %q has an expression in its script; pass it through env", name)
		}
		cmd := exec.Command("bash", "--noprofile", "--norc", "-e", "-c", st.Run) // #nosec G204 -- the repository's own workflow script
		cmd.Dir = work
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"RELEASE_FILES="+published,
			"GITHUB_REF=refs/tags/v"+version,
			"VERSION=",
		)
		if st.Env["VERSION"] == releaseVersion {
			cmd.Env = append(cmd.Env, "VERSION="+version)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("step %q: %w\n%s", name, err, out)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(work, "checksums.txt")) // #nosec G304 -- a file of this test's directory
	if err != nil {
		t.Fatal(err)
	}
	return string(manifest), nil
}

// publishChecksums writes one checksum file per name, except skip.
func publishChecksums(t *testing.T, names []string, skip string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if n == skip {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, n), []byte(checksumLine(n)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func checksumLine(name string) string {
	return strings.Repeat("0", 64) + "  " + strings.TrimSuffix(name, ".sha256") + "\n"
}

func TestReleaseChecksumManifestIsCompleteOrFails(t *testing.T) {
	version := strings.TrimPrefix(releaseAlphaTag, "v")
	names := checksumUploads(t, artifactJobs(t), version)
	if len(names) != 14 {
		t.Fatalf("the build jobs upload %d checksum files, want 14: %v", len(names), names)
	}

	t.Run("complete", func(t *testing.T) {
		manifest, err := runChecksumSteps(t, version, publishChecksums(t, names, ""))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(manifest, "\n"); got != len(names) {
			t.Errorf("checksums.txt has %d lines, want %d:\n%s", got, len(names), manifest)
		}
		for _, n := range names {
			if !strings.Contains(manifest, checksumLine(n)) {
				t.Errorf("checksums.txt lacks the line of %s", n)
			}
		}
	})
	for _, n := range names {
		t.Run("without "+n, func(t *testing.T) {
			_, err := runChecksumSteps(t, version, publishChecksums(t, names, n))
			if err == nil {
				t.Fatalf("the steps passed without %s", n)
			}
			if !strings.Contains(err.Error(), n) {
				t.Errorf("the failure does not name %s: %v", n, err)
			}
		})
	}
	t.Run("empty file", func(t *testing.T) {
		dir := publishChecksums(t, names, "")
		if err := os.Truncate(filepath.Join(dir, names[0]), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := runChecksumSteps(t, version, dir); err == nil {
			t.Fatalf("the steps passed with an empty %s", names[0])
		}
	})
	t.Run("no download", func(t *testing.T) {
		if _, err := runChecksumSteps(t, version, ""); err == nil {
			t.Fatal("the steps passed although no file was downloaded")
		}
	})
}

// imageTagsForRelease returns the tags docker/metadata-action v6 makes for a
// release of version from the tags input of a job. It knows the forms
// release.yml uses and refuses any other:
//   - a semver pattern gives the bare version for a prerelease, whatever text
//     surrounds {{version}}, and also adds "latest" for a stable version;
//   - a raw value is used as written, unless it is enabled only on the
//     default branch: a release runs on a tag.
func imageTagsForRelease(input, version string) ([]string, error) {
	core, _, prerelease := strings.Cut(version, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("version %q is not major.minor.patch", version)
	}
	var tags []string
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if pattern, ok := strings.CutPrefix(line, "type=semver,pattern="); ok && !strings.Contains(pattern, ",") {
			if prerelease {
				pattern = "{{version}}"
			} else {
				tags = append(tags, "latest")
			}
			tags = append(tags, strings.NewReplacer(
				"{{version}}", version, "{{major}}", parts[0], "{{minor}}", parts[1],
			).Replace(pattern))
			continue
		}
		if value, ok := strings.CutPrefix(line, "type=raw,value="); ok {
			value, option, _ := strings.Cut(value, ",")
			switch option {
			case "enable={{is_default_branch}}":
				continue
			case "":
				tags = append(tags, strings.ReplaceAll(value, releaseVersion, version))
				continue
			}
		}
		return nil, fmt.Errorf("unknown tag rule %q", line)
	}
	slices.Sort(tags)
	return slices.Compact(tags), nil
}

func TestReleaseStandardAndFIPSImagesNeverShareATag(t *testing.T) {
	jobs := artifactJobs(t)
	tagsOf := func(job, version string) []string {
		meta := artifactStepNamed(t, jobs, job, "Extract metadata")
		if f := meta.With["flavor"]; f != "" {
			t.Fatalf("job %s sets flavor %q, which this test does not model", job, f)
		}
		tags, err := imageTagsForRelease(meta.With["tags"], version)
		if err != nil {
			t.Fatalf("job %s: %v", job, err)
		}
		return tags
	}
	for _, version := range []string{strings.TrimPrefix(releaseAlphaTag, "v"), "1.2.3"} {
		t.Run(version, func(t *testing.T) {
			standard, fips := tagsOf("build-docker", version), tagsOf("build-docker-fips", version)
			if !slices.Contains(standard, version) {
				t.Errorf("standard image tags %v lack %s", standard, version)
			}
			if !slices.Contains(fips, version+"-fips") {
				t.Errorf("FIPS image tags %v lack %s-fips", fips, version)
			}
			for _, tag := range fips {
				if slices.Contains(standard, tag) {
					t.Errorf("tag %s is given to both the standard and the FIPS image", tag)
				}
			}
		})
	}
}

// TestImageTagsForRelease pins the two metadata-action rules the test above
// rests on.
func TestImageTagsForRelease(t *testing.T) {
	const suffixed = "type=semver,pattern={{version}}-fips"
	for _, tc := range []struct {
		input, version string
		want           []string
	}{
		{suffixed, "0.16.3-alpha", []string{"0.16.3-alpha"}},
		{suffixed, "1.2.3", []string{"1.2.3-fips", "latest"}},
		{"type=raw,value=" + releaseVersion + "-fips", "0.16.3-alpha", []string{"0.16.3-alpha-fips"}},
		{"type=raw,value=latest-fips,enable={{is_default_branch}}", "1.2.3", nil},
	} {
		got, err := imageTagsForRelease(tc.input, tc.version)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s for %s gives %v, want %v", tc.input, tc.version, got, tc.want)
		}
	}
	if _, err := imageTagsForRelease("type=sha", "1.2.3"); err == nil {
		t.Error("an unknown tag rule was accepted")
	}
}
