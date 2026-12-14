package buildgates

import (
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fixtureHandoverTag is the tag CI hands a fixture service's image over as
// (#3463); docker-compose.fixtures.yml runs it and the Makefile pulls into it.
func fixtureHandoverTag(service string) string {
	return "quicbaas-it-fixture-" + service + ":handover"
}

// integrationMakeN returns make -n's output for the given arguments.
func integrationMakeN(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Fatal("make not installed")
	}
	cmd := exec.Command("make", append([]string{"-n", "--no-print-directory", "IT_PROJECT=buildgates-it"}, args...)...)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// TestIntegrationFixtureImagesHandedOver proves every third-party fixture
// service the integration stack starts is pulled once (make
// integration-fixture-images) and run from its handover tag
// (docker-compose.fixtures.yml), so no shard pulls it from its registry
// (#3463).
func TestIntegrationFixtureImagesHandedOver(t *testing.T) {
	type service struct {
		Image      string `yaml:"image"`
		Build      any    `yaml:"build"`
		PullPolicy string `yaml:"pull_policy"`
	}
	var stack, fixtures struct {
		Services map[string]service `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.integration.yml")), &stack); err != nil {
		t.Fatalf("parse docker-compose.integration.yml: %v", err)
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.fixtures.yml")), &fixtures); err != nil {
		t.Fatalf("parse docker-compose.fixtures.yml: %v", err)
	}

	// A fixture is a service run from a third-party image: no build: and no
	// image variable. The Ollama services start only on a GPU or OLLAMA_CPU
	// run, never on a CI shard.
	var want []string
	for name, svc := range stack.Services {
		if svc.Build != nil || svc.Image == "" || strings.Contains(svc.Image, "${") || strings.HasPrefix(name, "ollama") {
			continue
		}
		if !strings.Contains(svc.Image, "@sha256:") {
			t.Errorf("fixture service %q image %q is not pinned by digest", name, svc.Image)
		}
		want = append(want, name)
	}
	sort.Strings(want)
	if len(want) == 0 {
		t.Fatal("docker-compose.integration.yml has no third-party fixture service")
	}

	eval := exec.Command("make", "-s", "--no-print-directory", "--eval", "buildgates-fixtures: ; @echo $(IT_FIXTURE_SERVICES)", "buildgates-fixtures")
	eval.Dir = repoRoot
	evalOut, err := eval.CombinedOutput()
	if err != nil {
		t.Fatalf("make: print IT_FIXTURE_SERVICES: %v\n%s", err, evalOut)
	}
	got := strings.Fields(string(evalOut))
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("Makefile IT_FIXTURE_SERVICES = %v; the stack's third-party fixture services are %v", got, want)
	}

	var wantTags []string
	for _, name := range want {
		wantTags = append(wantTags, fixtureHandoverTag(name))
		svc, ok := fixtures.Services[name]
		if !ok {
			t.Errorf("docker-compose.fixtures.yml does not override fixture service %q", name)
			continue
		}
		if svc.Image != fixtureHandoverTag(name) || svc.PullPolicy != "never" {
			t.Errorf("docker-compose.fixtures.yml %q: image %q pull_policy %q; want %q, never", name, svc.Image, svc.PullPolicy, fixtureHandoverTag(name))
		}
	}
	for name := range fixtures.Services {
		if _, ok := stack.Services[name]; !ok {
			t.Errorf("docker-compose.fixtures.yml overrides %q, which the integration stack does not have", name)
		}
	}

	cmd := exec.Command("make", "-s", "it-fixture-tags")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -s it-fixture-tags: %v\n%s", err, out)
	}
	tags := strings.Fields(string(out))
	sort.Strings(tags)
	sort.Strings(wantTags)
	if strings.Join(tags, " ") != strings.Join(wantTags, " ") {
		t.Errorf("make -s it-fixture-tags = %v; want %v", tags, wantTags)
	}

	pull := integrationMakeN(t, "integration-fixture-images")
	for _, frag := range []string{"config --images $svc", `docker pull "$ref"`, `docker tag "$ref" "quicbaas-it-fixture-$svc:handover"`} {
		if !strings.Contains(pull, frag) {
			t.Errorf("make integration-fixture-images does not run %q", frag)
		}
	}
}

// TestIntegrationTestStartsWithLoadedFixtures proves make integration-test
// IT_FIXTURES=1 checks the fixture images are loaded and starts the stack
// with up --pull never over docker-compose.fixtures.yml, and that a run
// without it keeps pulling as before (#3463).
func TestIntegrationTestStartsWithLoadedFixtures(t *testing.T) {
	out := integrationMakeN(t, "integration-test", "IT_PREBUILT=1", "IT_FIXTURES=1")
	if !strings.Contains(out, `UP_PULL="--pull never"`) || !strings.Contains(out, "up -d $UP_PULL ") {
		t.Error("make integration-test IT_FIXTURES=1 does not start the stack with up --pull never")
	}
	if !strings.Contains(out, "-f test/integration/docker-compose.fixtures.yml") {
		t.Error("make integration-test IT_FIXTURES=1 does not layer docker-compose.fixtures.yml over the stack")
	}
	for _, svc := range []string{"floci", "minio", "azurite", "fake-gcs-server"} {
		if !strings.Contains(out, fixtureHandoverTag(svc)) {
			t.Errorf("make integration-test IT_FIXTURES=1 does not check %s is loaded", fixtureHandoverTag(svc))
		}
	}
	if !strings.Contains(out, `if [ "1" = 1 ]; then echo`) && !strings.Contains(out, `if [ "1" = 1 ]; then \`) {
		t.Error("make integration-test IT_FIXTURES=1 does not take the fixture branch")
	}

	out = integrationMakeN(t, "integration-test")
	if !strings.Contains(out, `if [ "0" = 1 ]; then`) {
		t.Error("make integration-test without IT_FIXTURES must not take the fixture branch")
	}
}

// TestIntegrationTestFailsFastOnComposeUp proves a failing docker compose up
// fails make integration-test at once, before the 120 s health wait, so the
// job shows compose's own error rather than a health timeout (#3463).
func TestIntegrationTestFailsFastOnComposeUp(t *testing.T) {
	out := integrationMakeN(t, "integration-test", "IT_PREBUILT=1")
	up := regexp.MustCompile(`(?m)^.*compose[^\n]* up -d [^\n]*test-node1 test-node2 test-node3 test-selfreg[^\n]*$`)
	line := up.FindString(out)
	if line == "" {
		t.Fatal("make integration-test does not start the stack with docker compose up -d")
	}
	if !strings.HasPrefix(strings.TrimSpace(line), "if ! ") {
		t.Errorf("make integration-test ignores the exit status of docker compose up:\n%s", line)
	}
	i := strings.Index(out, line)
	wait := strings.Index(out, "Waiting for cluster nodes to be healthy")
	if wait < 0 || wait < i {
		t.Fatal("make integration-test has no health wait after docker compose up")
	}
	if !strings.Contains(out[i:wait], "exit 1") {
		t.Error("make integration-test does not exit between a failed docker compose up and the health wait")
	}
}

// TestCIIntegrationFixturesHandedOver proves CI pulls the fixture images in
// the integration-image job, saves them into the test-runner artifact, and
// each hosted shard loads them and runs make integration-test IT_FIXTURES
// (#3463).
