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
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #2614: every binary of a release is built with the same tags and settings, the checksum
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

// releaseLeg is one matrix entry of a job that builds release binaries.
type releaseLeg struct {
	Job      string `yaml:"-"`
	GOOS     string `yaml:"-"`
	Platform string `yaml:"platform"`
	Arch     string `yaml:"arch"`
	Variant  string `yaml:"variant"`
}

// releaseLegs returns every leg of the two jobs that build binaries.
func releaseLegs(t *testing.T, jobs map[string]artifactJob) []releaseLeg {
	t.Helper()
	var linux []releaseLeg
	include := jobs["build-binaries"].Strategy.Matrix["include"]
	if err := include.Decode(&linux); err != nil {
		t.Fatal(err)
	}
	for i := range linux {
		linux[i].Job, linux[i].GOOS = "build-binaries", "linux"
	}
	var arches []string
	arch := jobs["build-darwin-binaries"].Strategy.Matrix["arch"]
	if err := arch.Decode(&arches); err != nil {
		t.Fatal(err)
	}
	legs := linux
	for _, a := range arches {
		legs = append(legs, releaseLeg{Job: "build-darwin-binaries", GOOS: "darwin", Arch: a})
	}
	return legs
}

// fill puts the leg's values and version in for the expressions of a workflow
// value, and fails the test on an expression it does not know.
func (l releaseLeg) fill(t *testing.T, value, version string) string {
	t.Helper()
	suffix := ""
	if l.Variant == "fips" {
		suffix = "-fips"
	}
	filled := strings.NewReplacer(
		releaseVersion, version,
		"${{ matrix.platform }}", l.Platform,
		"${{ matrix.arch }}", l.Arch,
		"${{ matrix.variant }}", l.Variant,
		"${{ matrix.variant == 'fips' && '-fips' || '' }}", suffix,
	).Replace(value)
	if strings.Contains(filled, "${{") {
		t.Fatalf("job %s: this test cannot fill in %q", l.Job, value)
	}
	return filled
}

// uploads returns the files the job's upload step lists for the leg.
func (l releaseLeg) uploads(t *testing.T, jobs map[string]artifactJob, version string) []string {
	t.Helper()
	return strings.Fields(l.fill(t, artifactStepNamed(t, jobs, l.Job, "Upload release assets").With["files"], version))
}

const releaseTestCommit = "0123456789abcdef0123456789abcdef01234567"

// The stand-ins a build step finds on PATH. FAKE_STATE is a variable of the
// step alone: the container does not get it, so git and docker fail there.
const (
	// fakeReleaseGit knows one commit, made one day into the epoch.
	fakeReleaseGit = `#!/bin/sh
[ -n "${FAKE_STATE:-}" ] || { echo "git: not found in the container" >&2; exit 127; }
case "$*" in
  "rev-parse HEAD") echo ` + releaseTestCommit + ` ;;
  "log -1 --format=%ct") echo 86400 ;;
  *) echo "unexpected: git $*" >&2; exit 2 ;;
esac
`
	// fakeBuildDocker runs one container: its file system is $FAKE_STATE/src,
	// and its command sees PATH and the -e values only.
	fakeBuildDocker = `#!/bin/sh
set -eu
state=${FAKE_STATE:?}
bad() { echo "unexpected: docker $*" >&2; exit 2; }
all=$*
case "$all" in
  create\ *)
    shift
    workdir=
    : > "${state:?}/env"
    while [ $# -gt 0 ]; do
      case $1 in
        -w) workdir=$2; shift 2 ;;
        -e) case $2 in *=*) ;; *) bad "$all" ;; esac
            printf '%s\n' "$2" >> "${state:?}/env"; shift 2 ;;
        -*) bad "$all" ;;
        *) break ;;
      esac
    done
    [ "$workdir" = /src ] && [ $# -ge 2 ] || bad "$all"
    printf '%s' "$1" > "${state:?}/image"
    shift
    printf '%s\n' "$@" > "${state:?}/command"
    echo cid ;;
  "cp . cid:/src") mkdir "${state:?}/src"; cp -R . "${state:?}/src" ;;
  "start -a cid")
    set --
    while IFS= read -r line; do set -- "$@" "$line"; done < "${state:?}/env"
    while IFS= read -r line; do set -- "$@" "$line"; done < "${state:?}/command"
    cd "${state:?}/src"
    exec env -i "PATH=$PATH" "$@" ;;
  "cp cid:/src/dist/. .") cp -R "${state:?}/src/dist/." . ;;
  "rm cid") ;;
  *) bad "$all" ;;
esac
`
	// fakeReleaseGo writes how it was called into the file named by -o.
	fakeReleaseGo = `#!/bin/sh
out= prev=
for arg in "$@"; do
  [ "$prev" != -o ] || out=$arg
  prev=$arg
done
{
  echo "go $* "
  echo "CGO_ENABLED=${CGO_ENABLED:-}"
  echo "GOOS=${GOOS:-}"
  echo "GOARCH=${GOARCH:-}"
  echo "GOFIPS140=${GOFIPS140:-}"
} > "${out:?}"
`
	fakeFailingGo = "#!/bin/sh\necho 'go: build failed' >&2\nexit 1\n"
)

// runBuildStep runs the leg's "Build binaries" step as the runner does, with
// goTool as the go command, and returns the directory it ran in.
func runBuildStep(t *testing.T, jobs map[string]artifactJob, leg releaseLeg, version, goTool string) (string, error) {
	t.Helper()
	st := artifactStepNamed(t, jobs, leg.Job, "Build binaries")
	if strings.Contains(st.Run, "${{") {
		t.Fatalf("job %s: step %q has an expression in its script; pass it through env", leg.Job, st.Name)
	}
	work, bin, state := t.TempDir(), t.TempDir(), t.TempDir()
	for name, script := range map[string]string{"git": fakeReleaseGit, "docker": fakeBuildDocker, "go": goTool} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil { // #nosec G306 -- the stand-in has to be executable
			t.Fatal(err)
		}
	}
	// The checkout's VERSION file is not the released version: the step has to
	// pass its own.
	if err := os.Mkdir(filepath.Join(work, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"VERSION":                  "0.0.1-checkout\n",
		"scripts/release-build.sh": readFile(t, filepath.Join(repoRoot, "scripts", "release-build.sh")),
	} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	image := parseReleaseRuns(t, readRelease(t)).Env["GO_TOOLCHAIN_IMAGE"]

	cmd := exec.Command("bash", "--noprofile", "--norc", "-e", "-c", st.Run) // #nosec G204 -- the repository's own workflow script
	cmd.Dir = work
	// Nothing of this process but PATH: a VERSION or GIT_COMMIT it holds would
	// hide one the step does not set.
	cmd.Env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"FAKE_STATE=" + state,
		"GO_TOOLCHAIN_IMAGE=" + image,
	}
	for name, value := range st.Env {
		cmd.Env = append(cmd.Env, name+"="+leg.fill(t, value, version))
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return work, fmt.Errorf("step %q: %w\n%s", st.Name, err, out)
	}
	if got := readFile(t, filepath.Join(state, "image")); got != image {
		t.Errorf("job %s builds in %q, want %q", leg.Job, got, image)
	}
	return work, nil
}

// TestReleaseBuildStepsMakeTheUploadedFiles runs the build step of every leg
// (#3809): it writes each file the upload step lists, and each binary is built
// for its leg from the commit alone.
func TestReleaseBuildStepsMakeTheUploadedFiles(t *testing.T) {
	jobs := artifactJobs(t)
	version := strings.TrimPrefix(releaseAlphaTag, "v")
	legs := releaseLegs(t, jobs)
	if len(legs) != 6 {
		t.Fatalf("the release has %d binary legs, want 6: %+v", len(legs), legs)
	}
	for _, leg := range legs {
		t.Run(strings.TrimSuffix(leg.GOOS+"-"+leg.Arch+"-"+leg.Variant, "-"), func(t *testing.T) {
			work, err := runBuildStep(t, jobs, leg, version, fakeReleaseGo)
			if err != nil {
				t.Fatal(err)
			}
			fips := "off"
			if leg.Variant == "fips" {
				fips = "v1.0.0"
			}
			const stamp = " -X github.com/jeremyhahn/go-quicbaas/pkg/version."
			files := leg.uploads(t, jobs, version)
			if len(files) != 4 {
				t.Errorf("the upload step lists %d files, want 4: %v", len(files), files)
			}
			for _, name := range files {
				raw, err := os.ReadFile(filepath.Join(work, name)) // #nosec G304 -- a file of this test's directory
				if err != nil {
					t.Errorf("the upload step lists a file the build step does not write: %v", err)
					continue
				}
				if len(raw) == 0 {
					t.Errorf("%s is empty", name)
				}
				if strings.HasSuffix(name, ".sha256") {
					continue
				}
				command, _, _ := strings.Cut(name, "-")
				for _, want := range []string{
					"go build ", " -trimpath ", " -buildvcs=false ", " -tags gms_pure_go ",
					stamp + "Version=" + version + " ",
					stamp + "GitCommit=" + releaseTestCommit + " ",
					stamp + "BuildTime=1970-01-02T00:00:00Z ",
					" ./cmd/" + command + " \n",
					"\nCGO_ENABLED=0\n", "\nGOOS=" + leg.GOOS + "\n", "\nGOARCH=" + leg.Arch + "\n", "\nGOFIPS140=" + fips + "\n",
				} {
					if !strings.Contains(string(raw), want) {
						t.Errorf("%s was not built with %q:\n%s", name, want, raw)
					}
				}
			}
		})
	}
	t.Run("go fails", func(t *testing.T) {
		for _, leg := range []releaseLeg{legs[0], legs[len(legs)-1]} {
			if _, err := runBuildStep(t, jobs, leg, version, fakeFailingGo); err == nil {
				t.Errorf("job %s: the build step passed although go failed", leg.Job)
			} else if !strings.Contains(err.Error(), "go: build failed") {
				t.Errorf("job %s: the build step failed before go did: %v", leg.Job, err)
			}
		}
	})
}

// checksumUploads returns every .sha256 file the build jobs upload for
// version, with each matrix entry filled in.
func checksumUploads(t *testing.T, jobs map[string]artifactJob, version string) []string {
	t.Helper()
	const fipsSuffix = "${{ matrix.variant == 'fips' && '-fips' || '' }}"
	var files []string
	for _, name := range []string{"build-binaries", "build-darwin-binaries", "build-sdk"} {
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
	if len(names) != 13 {
		t.Fatalf("the build jobs upload %d checksum files, want 13: %v", len(names), names)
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
