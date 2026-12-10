package buildgates

import (
	"os/exec"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// testRunnerImage is the tag the integration compose stack's test-runner
// image is built under and run from (#3002).
const testRunnerImage = "${IT_TEST_IMAGE:-quicbaas-integration-test:local}"

// TestIntegrationComposeRunsOneTaggedTestImage proves the integration stack
// builds its test-runner image once, under the IT_TEST_IMAGE tag, and that
// certs-init runs that tag rather than building the same Dockerfile again, so
// an image built elsewhere (CI's integration-image job) can be loaded and run.
// It also proves the runner's Go build cache is the /go-build-cache volume the
// image's pre-built test binaries seed.
func TestIntegrationComposeRunsOneTaggedTestImage(t *testing.T) {
	var doc struct {
		Services map[string]struct {
			Image       string    `yaml:"image"`
			PullPolicy  string    `yaml:"pull_policy"`
			Build       yaml.Node `yaml:"build"`
			Environment []string  `yaml:"environment"`
			Volumes     []string  `yaml:"volumes"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.integration.yml")), &doc); err != nil {
		t.Fatalf("parse docker-compose.integration.yml: %v", err)
	}
	runner, ok := doc.Services["integration-test"]
	if !ok {
		t.Fatal("docker-compose.integration.yml has no integration-test service")
	}
	if runner.Image != testRunnerImage {
		t.Errorf("integration-test image = %q; want %q", runner.Image, testRunnerImage)
	}
	if runner.Build.Kind == 0 {
		t.Error("integration-test has no build; it is the one service that builds the test-runner image")
	}
	if !containsString(runner.Environment, "GOCACHE=/go-build-cache") {
		t.Error("integration-test does not set GOCACHE=/go-build-cache, where the image holds the pre-built test binaries")
	}
	if !containsString(runner.Volumes, "integration-gocache:/go-build-cache") {
		t.Error("integration-test does not mount the integration-gocache volume at /go-build-cache, which the image seeds")
	}

	certs, ok := doc.Services["certs-init"]
	if !ok {
		t.Fatal("docker-compose.integration.yml has no certs-init service")
	}
	if certs.Image != testRunnerImage {
		t.Errorf("certs-init image = %q; want %q (the test-runner image)", certs.Image, testRunnerImage)
	}
	if certs.Build.Kind != 0 {
		t.Error("certs-init builds its own image; it must run the test-runner image integration-test builds")
	}
	if certs.PullPolicy != "never" {
		t.Errorf("certs-init pull_policy = %q; want never (the image is built or loaded, never pulled)", certs.PullPolicy)
	}
}

// TestIntegrationDockerfilePrebuildsTestBinaries proves the test-runner image
// compiles the integration test binaries into /go-build-cache without running
// them, and that the server and CLI builds use a BuildKit Go build-cache mount.
func TestIntegrationDockerfilePrebuildsTestBinaries(t *testing.T) {
	src := readRepoFile(t, "test", "integration", "Dockerfile")
	if !strings.Contains(src, "GOCACHE=/go-build-cache go test ") || !strings.Contains(src, "-exec /bin/true") {
		t.Error("test/integration/Dockerfile does not pre-build the integration test binaries into /go-build-cache (go test -exec /bin/true)")
	}
	if n := strings.Count(src, "--mount=type=cache,id=quicbaas-it-gobuild,target=/root/.cache/go-build"); n < 2 {
		t.Errorf("test/integration/Dockerfile has %d Go build-cache mounts; want one on each of the quicbaasd and quicbaas builds", n)
	}
}

// TestIntegrationTestPrebuiltBuildsNothing proves make integration-test
// IT_PREBUILT=1 runs loaded images: it neither builds the integration node
// image nor (in its recipe) reaches the compose build without the check that
// both images are loaded, while the default still builds. It also proves
// make integration-images builds the test-runner service under IT_TEST_IMAGE.
func TestIntegrationTestPrebuiltBuildsNothing(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	dryRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("make", append([]string{"-n", "--no-print-directory", "IT_PROJECT=buildgates-it"}, args...)...)
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make -n %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	const nodeImageBuild = "devcontainer_build()"

	if out := dryRun("integration-test"); !strings.Contains(out, nodeImageBuild) {
		t.Error("make integration-test no longer builds the integration node image")
	}
	out := dryRun("integration-test", "IT_PREBUILT=1")
	if strings.Contains(out, nodeImageBuild) {
		t.Error("make integration-test IT_PREBUILT=1 builds the integration node image; it must run the loaded one")
	}
	if !strings.Contains(out, `if [ "1" = 1 ]`) || !strings.Contains(out, "image inspect") {
		t.Error("make integration-test IT_PREBUILT=1 does not check that the loaded images exist in place of building them")
	}

	out = dryRun("integration-images", "IT_TEST_IMAGE=buildgates-it-test:1")
	if !strings.Contains(out, nodeImageBuild) {
		t.Error("make integration-images does not build the integration node image")
	}
	if !strings.Contains(out, "build --build-arg BUILD_TAGS=") || !strings.HasSuffix(strings.TrimSpace(out), " integration-test") {
		t.Errorf("make integration-images does not end by building the integration-test service:\n%s", lastLine(out))
	}
	if !strings.Contains(out, "buildgates-it-test:1") {
		t.Error("make integration-images does not build under the IT_TEST_IMAGE tag")
	}
}

// TestCIIntegrationImageBuiltOnce proves the CI wiring of #3002: one
// integration-image job builds the integration node image and the test-runner
// image and uploads them, and every Integration shard needs that job, loads
// its images and runs make integration-test IT_PREBUILT=1 with no image
// builder of its own.
func TestCIIntegrationImageBuiltOnce(t *testing.T) {
	const (
		uploadPin   = "actions/upload-artifact@b7c566a772e6b6bfb58ed0dc250532a479d7789f"
		downloadPin = "actions/download-artifact@018cc2cf5baa6db3ef3c5f8a56943fffe632ef53"
		artifact    = "integration-images"
		builderStep = "Create the ci.slice image builder (self-hosted)"
	)
	type step struct {
		Name string         `yaml:"name"`
		Uses string         `yaml:"uses"`
		Run  string         `yaml:"run"`
		With map[string]any `yaml:"with"`
	}
	type job struct {
		Needs any               `yaml:"needs"`
		Env   map[string]string `yaml:"env"`
		Steps []step            `yaml:"steps"`
	}
	var wf struct {
		Jobs map[string]job `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	needsOf := func(j job) []string {
		switch v := j.Needs.(type) {
		case string:
			return []string{v}
		case []any:
			var out []string
			for _, n := range v {
				if s, ok := n.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
		return nil
	}

	producer, ok := wf.Jobs["integration-image"]
	if !ok {
		t.Fatal("ci.yml has no integration-image job: the integration images must be built once per run")
	}
	var builds, saves, uploads bool
	for _, s := range producer.Steps {
		if strings.Contains(s.Run, "make integration-images") {
			builds = true
		}
		if strings.Contains(s.Run, "docker save") && strings.Contains(s.Run, "$IT_IMAGE") && strings.Contains(s.Run, "$IT_TEST_IMAGE") {
			saves = true
		}
		if strings.HasPrefix(s.Uses, uploadPin) && s.With["name"] == artifact {
			uploads = true
		}
	}
	if !builds {
		t.Error("integration-image does not run make integration-images")
	}
	if !saves {
		t.Error("integration-image does not docker save both $IT_IMAGE and $IT_TEST_IMAGE")
	}
	if !uploads {
		t.Errorf("integration-image does not upload artifact %q with %s", artifact, uploadPin)
	}

	shard, ok := wf.Jobs["integration"]
	if !ok {
		t.Fatal("ci.yml has no integration job")
	}
	if !containsString(needsOf(shard), "integration-image") {
		t.Errorf("integration needs %v; it must need integration-image", needsOf(shard))
	}
	if !strings.Contains(shard.Env["IT_TEST_IMAGE"], "matrix.shard") {
		t.Errorf("integration env IT_TEST_IMAGE = %q; each shard must tag its own copy (matrix.shard)", shard.Env["IT_TEST_IMAGE"])
	}
	var runsPrebuilt, downloads bool
	for _, s := range shard.Steps {
		if strings.Contains(s.Run, "make integration-test") &&
			strings.Contains(s.Run, "IT_PREBUILT=1") && strings.Contains(s.Run, "IT_TEST_IMAGE=") {
			runsPrebuilt = true
		}
		if strings.HasPrefix(s.Uses, downloadPin) && s.With["name"] == artifact {
			downloads = true
		}
		if s.Name == builderStep {
			t.Errorf("integration still has the step %q; a shard builds no image", builderStep)
		}
	}
	if !runsPrebuilt {
		t.Error("integration does not run make integration-test with IT_PREBUILT=1 and IT_TEST_IMAGE=")
	}
	if !downloads {
		t.Errorf("integration does not download artifact %q with %s", artifact, downloadPin)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
