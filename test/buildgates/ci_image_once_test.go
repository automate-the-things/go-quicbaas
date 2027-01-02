package buildgates

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// onceWorkflow is the part of a workflow the image-once pins read.
type onceWorkflow struct {
	Jobs map[string]struct {
		RunsOn any        `yaml:"runs-on"`
		Steps  []onceStep `yaml:"steps"`
	} `yaml:"jobs"`
}

type onceStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Env  map[string]string `yaml:"env"`
	Run  string            `yaml:"run"`
}

// onceTagOf returns what scripts/ci-image-once.sh tag names $v from in step s:
// the step sets v itself, or its env reads v from the outputs of an earlier
// step of the job that sets it so and prints it (#4661).
func onceTagOf(steps []onceStep, s onceStep, v string) (string, bool) {
	set := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(v) + `=\$\(scripts/ci-image-once\.sh tag (.*)\)\s*$`)
	if m := set.FindStringSubmatch(s.Run); m != nil {
		return m[1], true
	}
	for _, from := range steps {
		if from.Name == s.Name {
			break
		}
		if from.ID == "" || s.Env[v] != "${{ steps."+from.ID+".outputs."+v+" }}" {
			continue
		}
		if m := set.FindStringSubmatch(from.Run); m != nil && strings.Contains(from.Run, `echo "`+v+`=$`+v+`"`) && strings.Contains(from.Run, `>> "$GITHUB_OUTPUT"`) {
			return m[1], true
		}
	}
	return "", false
}

func readOnceWorkflow(t *testing.T, name string) onceWorkflow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var wf onceWorkflow
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return wf
}

// imageBuildVar is the make variable that names the image each image-building
// target writes. make docker-build has none: it builds every image under
// its default names, so a self-hosted step must not run it.
var imageBuildVar = map[string]string{
	"docker-build-toolchain":         "TOOLCHAIN_IMAGE",
	"docker-build-toolchain-image":   "TOOLCHAIN_IMAGE",
	"docker-build-integration-image": "IT_IMAGE",
	"integration-images":             "IT_TEST_IMAGE",
	"docker-build":                   "",
}

// TestSelfHostedImageBuildsGoThroughOnceScript proves that no step of ci.yml,
// nightly.yml or scans.yml that can run on a self-hosted runner builds a
// toolchain or integration image except through scripts/ci-image-once.sh
// build, under the name the script's tag command gave: so a run builds each
// image once per host and its other jobs there wait for it or find it. The
// toolchain job, on ubuntu-latest alone, and a step guarded to a
// GitHub-hosted runner build as before. The integration-test-image job builds
// the test-runner image once per run, on either runner kind, and hands it to
// the run's jobs as an artifact (#4661).
func TestSelfHostedImageBuildsGoThroughOnceScript(t *testing.T) {
	makeRE := regexp.MustCompile(`\bmake\s+(docker-build-toolchain-image|docker-build-toolchain|docker-build-integration-image|integration-images|docker-build)(\s|$)`)
	onceRE := regexp.MustCompile(`^scripts/ci-image-once\.sh build (--own )?"\$(\w+)" -- make (\S+)( |$)`)
	for _, name := range []string{"ci.yml", "nightly.yml", "scans.yml"} {
		wf := readOnceWorkflow(t, name)
		builds, handedOver := 0, 0
		for jobName, j := range wf.Jobs {
			if name == "ci.yml" && jobName == "toolchain" {
				// The toolchain job builds on a GitHub-hosted runner alone.
				if ro, ok := j.RunsOn.(string); !ok || ro != "ubuntu-latest" {
					t.Errorf("ci.yml job toolchain runs on %v; it builds the toolchain image without scripts/ci-image-once.sh, so it must stay on ubuntu-latest", j.RunsOn)
				}
				continue
			}
			for _, s := range j.Steps {
				if strings.Contains(s.If, "runner.environment == 'github-hosted'") {
					continue
				}
				for _, line := range shellLogicalLines(s.Run) {
					m := makeRE.FindStringSubmatch(line)
					if m == nil {
						continue
					}
					target := m[1]
					where := name + " job " + jobName + " step " + strconvQuote(s.Name)
					if name == "ci.yml" && jobName == "integration-test-image" && target == "integration-images" {
						// The run's one build of the test-runner image (#4661):
						// one job of the run, so no second job builds beside it.
						handedOver++
						if !strings.Contains(line, `IT_TEST_IMAGE="$IT_TEST_IMAGE"`) || !strings.Contains(line, "IT_NODE_IMAGE=skip") {
							t.Errorf("%s does not build the one image it hands over: %q", where, line)
						}
						continue
					}
					o := onceRE.FindStringSubmatch(line)
					if o == nil || o[3] != target {
						t.Errorf("%s runs make %s outside scripts/ci-image-once.sh build: %q", where, target, line)
						continue
					}
					builds++
					v := imageBuildVar[target]
					if v == "" {
						t.Errorf("%s builds make %s through the script; it names no image, build each image by its own target", where, target)
						continue
					}
					if !regexp.MustCompile(`\s` + v + `="\$` + regexp.QuoteMeta(o[2]) + `"(\s|$)`).MatchString(line) {
						t.Errorf("%s builds $%s but does not pass %s=\"$%s\" to make %s: %q", where, o[2], v, o[2], target, line)
					}
					if _, ok := onceTagOf(j.Steps, s, o[2]); !ok {
						t.Errorf("%s builds $%s, which is not named by scripts/ci-image-once.sh tag", where, o[2])
					}
				}
			}
		}
		if builds == 0 {
			t.Errorf("%s: no image build through scripts/ci-image-once.sh found; the pin reads nothing", name)
		}
		if name == "ci.yml" && handedOver != 1 {
			t.Errorf("ci.yml job integration-test-image builds the test-runner image on a self-hosted runner in %d places; want 1, handed to the run's jobs", handedOver)
		}
	}
}

// strconvQuote quotes a step name for a message.
func strconvQuote(s string) string { return `"` + s + `"` }

// TestIntegrationShardImagesSharedPerRunAndHost proves that each integration
// shard on a self-hosted runner names its integration and test-runner images
// by the run alone (scripts/ci-image-once.sh tag, with no shard or job in the
// name), so every shard of the run on that host shares the one image, can build
// each through scripts/ci-image-once.sh, and hands both names and
// IT_PREBUILT=1 to its later steps.
func TestIntegrationShardImagesSharedPerRunAndHost(t *testing.T) {
	const selfHosted = "${{ runner.environment == 'self-hosted' }}"
	wf := readOnceWorkflow(t, "ci.yml")
	j, ok := wf.Jobs["integration"]
	if !ok {
		t.Fatal("ci.yml has no integration job")
	}
	for _, v := range []string{"it", "tt"} {
		builds := 0
		for _, s := range j.Steps {
			if !regexp.MustCompile(`(?m)^\s*scripts/ci-image-once\.sh build (--own )?"\$` + v + `" -- make `).MatchString(strings.Join(shellLogicalLines(s.Run), "\n")) {
				continue
			}
			builds++
			if !strings.Contains(s.If, "runner.environment == 'self-hosted'") {
				t.Errorf("step %q builds $%s under if %q; want a step for self-hosted runners", s.Name, v, s.If)
			}
			tag, ok := onceTagOf(j.Steps, s, v)
			if !ok {
				t.Errorf("step %q does not name $%s by scripts/ci-image-once.sh tag", s.Name, v)
			}
			for _, perShard := range []string{"matrix.", "github.job", "strategy.", "IT_SHARD"} {
				if strings.Contains(tag, perShard) {
					t.Errorf("step %q names $%s by %s (%q); the run's shards on a host share one image", s.Name, v, perShard, tag)
				}
			}
		}
		if builds != 1 {
			t.Errorf("ci.yml integration job builds $%s through scripts/ci-image-once.sh build in %d steps; want 1", v, builds)
		}
	}
	handed := 0
	for _, s := range j.Steps {
		if s.If != selfHosted || !strings.Contains(s.Run, "IT_PREBUILT=1") {
			continue
		}
		handed++
		for _, want := range []string{`IT_IMAGE=$it`, `IT_TEST_IMAGE=$tt`, `IT_PREBUILT=1`} {
			if !strings.Contains(s.Run, want) || !strings.Contains(s.Run, "GITHUB_ENV") {
				t.Errorf("step %q does not hand %s to the shard's later steps through GITHUB_ENV", s.Name, want)
			}
		}
		for _, v := range []string{"it", "tt"} {
			if _, ok := onceTagOf(j.Steps, s, v); !ok {
				t.Errorf("step %q hands $%s over, which is not named by scripts/ci-image-once.sh tag", s.Name, v)
			}
		}
	}
	if handed != 1 {
		t.Errorf("ci.yml integration job has %d self-hosted steps that hand IT_PREBUILT=1 on; want 1", handed)
	}
}

// TestIntegrationTeardownLeavesRunImage proves that the integration stack's
// teardown removes the test-runner image only when it is not the run's
// shared one (tagged -r<run id>-<attempt>), and that every teardown path goes
// through IT_TEST_IMAGE_RM: another shard of the run on the same host may
// still use the image.
func TestIntegrationTeardownLeavesRunImage(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "docker")
	calls := filepath.Join(dir, "calls")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho \"$*\" >> \""+calls+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		image  string
		remove bool
	}{
		{"buildgates-it-test-r7-2", false},
		{"buildgates-it-test-r7-1", true},
		{"buildgates-it-test-r8-2", true},
		{"buildgates-it-test:local", true},
	} {
		mk := exec.Command("make", "-s", "--no-print-directory", "print-IT_TEST_IMAGE_RM", "IT_TEST_IMAGE="+c.image, "DOCKER="+stub)
		mk.Dir = repoRoot
		// print-% echoes the value through a shell, which expands the run id
		// and attempt there: both runs see the same run.
		mk.Env = append(os.Environ(), "GITHUB_RUN_ID=7", "GITHUB_RUN_ATTEMPT=2")
		out, err := mk.Output()
		if err != nil {
			t.Fatalf("make print-IT_TEST_IMAGE_RM: %v", err)
		}
		_ = os.Remove(calls)
		cmd := exec.Command("bash", "-c", strings.TrimSpace(string(out)))
		cmd.Env = append(os.Environ(), "GITHUB_RUN_ID=7", "GITHUB_RUN_ATTEMPT=2")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("run IT_TEST_IMAGE_RM for %s: %v\n%s", c.image, err, b)
		}
		got, _ := os.ReadFile(calls)
		removed := strings.Contains(string(got), "image rm "+c.image)
		if removed != c.remove {
			t.Errorf("teardown in run 7 attempt 2 with IT_TEST_IMAGE=%s: removed=%v, want %v (docker calls: %q)", c.image, removed, c.remove, got)
		}
	}
	b, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, `image rm "$(IT_TEST_IMAGE)"`) && !strings.HasPrefix(line, "IT_TEST_IMAGE_RM = ") {
			t.Errorf("Makefile removes $(IT_TEST_IMAGE) outside IT_TEST_IMAGE_RM: %q", strings.TrimSpace(line))
		}
	}
	if n := strings.Count(string(b), "$(IT_TEST_IMAGE_RM)"); n < 2 {
		t.Errorf("Makefile uses $(IT_TEST_IMAGE_RM) %d times; want the exit trap and the teardown", n)
	}
}
