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
