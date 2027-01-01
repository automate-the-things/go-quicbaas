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

// TestIntegrationRunnerCarriesNodePackageBinaries keeps the binaries the
// node-package tests start (#3522) in the test-runner image: the shard that
// runs every unnamed package runs test/integration/node-package, which needs
// the daemon, the daemon built with the TPM simulator, and the CLI.
func TestIntegrationRunnerCarriesNodePackageBinaries(t *testing.T) {
	var doc struct {
		Services map[string]struct {
			Environment []string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.integration.yml")), &doc); err != nil {
		t.Fatalf("parse docker-compose.integration.yml: %v", err)
	}
	runner, ok := doc.Services["integration-test"]
	if !ok {
		t.Fatal("docker-compose.integration.yml has no integration-test service")
	}
	for _, want := range []string{
		"QUICBAASD_BINARY=/usr/local/bin/quicbaasd",
		"QUICBAASD_TPMSIM_BINARY=/usr/local/bin/quicbaasd-tpmsim",
		"QUICBAAS_BINARY=/workspace/go-quicbaas/bin/quicbaas",
	} {
		if !containsString(runner.Environment, want) {
			t.Errorf("integration-test does not set %s, which the node-package tests start", want)
		}
	}

	src := readRepoFile(t, "test", "integration", "Dockerfile")
	built := false
	for _, run := range dockerfileRuns(src) {
		if strings.Contains(run, "CGO_ENABLED=1") && strings.Contains(run, "tpm_simulator") &&
			strings.Contains(run, "-o bin/quicbaasd-tpmsim ./cmd/quicbaasd") {
			built = true
		}
	}
	if !built {
		t.Error("test/integration/Dockerfile has no CGO_ENABLED=1 build of ./cmd/quicbaasd with tag tpm_simulator into bin/quicbaasd-tpmsim")
	}
	copyLine := "COPY --from=builder /workspace/go-quicbaas/bin/quicbaasd-tpmsim /usr/local/bin/quicbaasd-tpmsim"
	copied := false
	for _, line := range strings.Split(src, "\n") {
		if strings.TrimSpace(line) == copyLine {
			copied = true
		}
	}
	if !copied {
		t.Errorf("test/integration/Dockerfile does not %s", copyLine)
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
		t.Fatal("make not installed")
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

	// CI's integration-test-image job (#3507) builds the test-runner image
	// alone, in parallel with the node image's job: IT_NODE_IMAGE=skip
	// builds no node image and still ends with the test-runner build.
	out = dryRun("integration-images", "IT_TEST_IMAGE=buildgates-it-test:1", "IT_NODE_IMAGE=skip")
	if strings.Contains(out, nodeImageBuild) || strings.Contains(out, "docker-build-integration-image") {
		t.Error("make integration-images IT_NODE_IMAGE=skip builds the integration node image; the node image's own job builds it")
	}
	if !strings.Contains(out, "build --build-arg BUILD_TAGS=") || !strings.HasSuffix(strings.TrimSpace(out), " integration-test") {
		t.Errorf("make integration-images IT_NODE_IMAGE=skip does not end by building the integration-test service:\n%s", lastLine(out))
	}
	if !strings.Contains(out, "buildgates-it-test:1") {
		t.Error("make integration-images IT_NODE_IMAGE=skip does not build under the IT_TEST_IMAGE tag")
	}
}

// TestCIIntegrationImageBuiltOnce proves the CI wiring of #3002 and #3507:
// the integration-image job builds the integration node image once, the
// integration-test-image job builds the test-runner image once in parallel
// (make integration-images IT_NODE_IMAGE=skip, so the node binary is not
// compiled a second time), each uploads its image, and every Integration
// shard needs both jobs, loads their images and runs make integration-test
// IT_PREBUILT=1 with no image builder of its own. The CI Gate needs and
// checks both jobs.
func TestCIIntegrationImageBuiltOnce(t *testing.T) {
	const (
		uploadPin   = "actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9"
		downloadPin = "actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333"
		artifact    = "integration-test-image-${{ github.run_attempt }}"
		// A shard downloads the name the producer wrote to its outputs (#4677).
		downloadName = "${{ needs.integration-test-image.outputs.artifact }}"
		hosted       = "runner.environment == 'github-hosted'"
		shardMake    = `make integration-test IT_PREBUILT="${IT_PREBUILT:-0}"`
	)
	type step struct {
		Name string         `yaml:"name"`
		If   string         `yaml:"if"`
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

	// The integration-image job builds the node image once and builds no
	// test-runner image.
	node, ok := wf.Jobs["integration-image"]
	if !ok {
		t.Fatal("ci.yml has no integration-image job: the integration node image must be built once per run")
	}
	nodeBuilds := 0
	for _, s := range node.Steps {
		if strings.Contains(s.Run, "make docker-build-integration-image") {
			nodeBuilds++
		}
		if strings.Contains(s.Run, "make integration-images") {
			t.Errorf("integration-image step %q runs make integration-images; the test-runner image builds in integration-test-image", s.Name)
		}
	}
	if nodeBuilds != 1 {
		t.Errorf("integration-image runs make docker-build-integration-image in %d steps; want 1", nodeBuilds)
	}

	// The integration-test-image job builds the test-runner image once,
	// without a second node build, and hands it over as an artifact.
	producer, ok := wf.Jobs["integration-test-image"]
	if !ok {
		t.Fatal("ci.yml has no integration-test-image job: the test-runner image must be built once per run, in parallel with the node image")
	}
	if !strings.Contains(producer.Env["IT_TEST_IMAGE"], "-image") {
		t.Errorf("integration-test-image env IT_TEST_IMAGE = %q; it must name the run's one test-runner image", producer.Env["IT_TEST_IMAGE"])
	}
	if needs := needsOf(producer); containsString(needs, "integration-image") {
		t.Errorf("integration-test-image needs %v; it must not wait on the node image's job", needs)
	}
	var builds, saves, uploads bool
	for _, s := range producer.Steps {
		if strings.Contains(s.Run, "make docker-build-integration-image") {
			t.Errorf("integration-test-image step %q builds the node image; integration-image builds it once", s.Name)
		}
		if strings.Contains(s.Run, "make integration-images") {
			if !strings.Contains(s.Run, "IT_NODE_IMAGE=skip") {
				t.Errorf("integration-test-image step %q runs make integration-images without IT_NODE_IMAGE=skip; it would build the node image a second time", s.Name)
			}
			if strings.Contains(s.If, hosted) {
				builds = true
			}
		}
		if strings.Contains(s.Run, `docker save "$IT_TEST_IMAGE"`) && strings.Contains(s.Run, "it-test.tar.gz") {
			saves = true
		}
		if strings.HasPrefix(s.Uses, uploadPin) && s.With["name"] == artifact {
			uploads = true
		}
	}
	if !builds {
		t.Errorf("integration-test-image does not run make integration-images on a hosted runner (if: %s)", hosted)
	}
	if !saves {
		t.Error(`integration-test-image does not docker save "$IT_TEST_IMAGE" to it-test.tar.gz`)
	}
	if !uploads {
		t.Errorf("integration-test-image does not upload artifact %q with %s", artifact, uploadPin)
	}
	// make integration-images runs in two forms, each exactly once. On a
	// hosted runner integration-test-image runs it bare and hands the image
	// over. On a self-hosted runner the job integration runs it as the
	// command of scripts/ci-image-once.sh, which builds it once per run and
	// host, with the run's tag as IT_TEST_IMAGE on the make command line.
	const selfHosted = "${{ runner.environment == 'self-hosted' }}"
	onceCall := regexp.MustCompile(`^scripts/ci-image-once\.sh build "\$(\w+)" -- make integration-images `)
	type imagesCall struct{ job, step, ifc, tagVar, line, run string }
	var bare, once []imagesCall
	for name, j := range wf.Jobs {
		for _, s := range j.Steps {
			for _, l := range shellLogicalLines(s.Run) {
				n := strings.Count(l, "make integration-images")
				if n == 0 {
					continue
				}
				c := imagesCall{job: name, step: s.Name, ifc: s.If, line: l, run: s.Run}
				if m := onceCall.FindStringSubmatch(l); m != nil {
					c.tagVar = m[1]
					once = append(once, c)
					n--
				}
				for ; n > 0; n-- {
					bare = append(bare, c)
				}
			}
		}
	}
	where := func(cs []imagesCall) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.job+"/"+c.step+" (if: "+c.ifc+")")
		}
		return out
	}
	if len(bare) != 1 || bare[0].job != "integration-test-image" || !strings.Contains(bare[0].ifc, hosted) {
		t.Errorf("ci.yml runs make integration-images outside scripts/ci-image-once.sh in %v; want exactly once, in integration-test-image, in a step for hosted runners (if: %s)", where(bare), hosted)
	}
	if len(once) != 1 || once[0].job != "integration" || once[0].ifc != selfHosted {
		t.Errorf("ci.yml runs make integration-images through scripts/ci-image-once.sh in %v; want exactly once, in integration, in a step whose if is exactly %s", where(once), selfHosted)
	} else {
		c := once[0]
		named := regexp.MustCompile(`\sIT_TEST_IMAGE="\$` + c.tagVar + `"(\s|$)`)
		tagged := regexp.MustCompile(`(?m)^\s*` + c.tagVar + `=\$\(scripts/ci-image-once\.sh tag `)
		if !named.MatchString(c.line) || !tagged.MatchString(c.run) {
			t.Errorf("integration step %q builds the test-runner image through scripts/ci-image-once.sh as $%s; the make command line must name IT_TEST_IMAGE=\"$%s\", set from scripts/ci-image-once.sh tag (the run's tag)", c.step, c.tagVar, c.tagVar)
		}
	}

	// Each hosted shard downloads that artifact, loads and tags it, and runs
	// make integration-test with IT_PREBUILT=1; no shard builds the
	// test-runner image itself.
	shard, ok := wf.Jobs["integration"]
	if !ok {
		t.Fatal("ci.yml has no integration job")
	}
	for _, need := range []string{"integration-image", "integration-test-image"} {
		if !containsString(needsOf(shard), need) {
			t.Errorf("integration needs %v; it must need %s", needsOf(shard), need)
		}
	}
	if !strings.Contains(shard.Env["IT_TEST_IMAGE"], "matrix.shard") {
		t.Errorf("integration env IT_TEST_IMAGE = %q; each shard must tag its own copy (matrix.shard)", shard.Env["IT_TEST_IMAGE"])
	}
	download, load, run := -1, -1, -1
	for i, s := range shard.Steps {
		if strings.HasPrefix(s.Uses, downloadPin) && s.With["name"] == downloadName && strings.Contains(s.If, hosted) {
			download = i
		}
		if strings.Contains(s.Run, "it-test.tar.gz") && strings.Contains(s.Run, "docker load") &&
			strings.Contains(s.Run, `docker tag "$SRC_TEST_IMAGE" "$IT_TEST_IMAGE"`) &&
			strings.Contains(s.Run, `echo "IT_PREBUILT=1" >> "$GITHUB_ENV"`) && strings.Contains(s.If, hosted) {
			load = i
		}
		if strings.Contains(s.Run, shardMake) && strings.Contains(s.Run, `IT_TEST_IMAGE="$IT_TEST_IMAGE"`) {
			run = i
		}
		if strings.Contains(s.Run, "make integration-images") && s.If != selfHosted {
			t.Errorf("integration step %q runs make integration-images on a hosted runner (if: %q); a hosted shard loads the test-runner image, it does not build it", s.Name, s.If)
		}
	}
	if download < 0 {
		t.Errorf("integration does not download artifact %q with %s on a hosted runner", downloadName, downloadPin)
	}
	if load < 0 {
		t.Error("integration does not load it-test.tar.gz, tag it as $IT_TEST_IMAGE and set IT_PREBUILT=1 on a hosted runner")
	}
	if run < 0 {
		t.Errorf("integration does not run %s with IT_TEST_IMAGE=\"$IT_TEST_IMAGE\"", shardMake)
	}
	if download >= 0 && load >= 0 && run >= 0 && (download >= load || load >= run) {
		t.Errorf("integration steps out of order: download %d, load %d, make %d; the image must be loaded before make integration-test", download, load, run)
	}

	// The CI Gate needs and checks both image jobs.
	gate, ok := wf.Jobs["ci-gate"]
	if !ok {
		t.Fatal("ci.yml has no ci-gate job")
	}
	for _, need := range []string{"integration-image", "integration-test-image"} {
		if !containsString(needsOf(gate), need) {
			t.Errorf("ci-gate needs %v; it must need %s", needsOf(gate), need)
		}
		check := "check " + need + ` "${{ needs.` + need + `.result }}"`
		checked := false
		for _, s := range gate.Steps {
			if strings.Contains(s.Run, check) {
				checked = true
			}
		}
		if !checked {
			t.Errorf("ci-gate does not run %s", check)
		}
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

// shellLogicalLines splits a run script into its logical lines: a line that
// ends in a backslash continues on the next, and runs of blanks collapse to
// one space.
func shellLogicalLines(run string) []string {
	var out []string
	cur := ""
	for _, l := range strings.Split(run, "\n") {
		l = strings.TrimRight(l, " \t")
		cont := strings.HasSuffix(l, "\\")
		cur += " " + strings.TrimSuffix(l, "\\")
		if cont {
			continue
		}
		if f := strings.Fields(cur); len(f) > 0 {
			out = append(out, strings.Join(f, " "))
		}
		cur = ""
	}
	if f := strings.Fields(cur); len(f) > 0 {
		out = append(out, strings.Join(f, " "))
	}
	return out
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// integrationImagesBuild dry-runs make integration-images with args and
// returns its BUILD_TAGS build arg and the compose services it builds.
func integrationImagesBuild(t *testing.T, args ...string) (tags string, services []string) {
	t.Helper()
	cmd := exec.Command("make", append([]string{"-n", "--no-print-directory", "IT_PROJECT=buildgates-it", "integration-images"}, args...)...)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n integration-images %v: %v\n%s", args, err, out)
	}
	line := lastLine(string(out))
	const arg = `build --build-arg BUILD_TAGS="`
	i := strings.Index(line, arg)
	if i < 0 {
		t.Fatalf("make -n integration-images %v does not end with a compose build carrying BUILD_TAGS:\n%s", args, line)
	}
	rest := line[i+len(arg):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		t.Fatalf("make -n integration-images %v: unterminated BUILD_TAGS arg:\n%s", args, line)
	}
	return strings.Join(strings.Fields(rest[:j]), " "), strings.Fields(rest[j+1:])
}

// TestIntegrationImagesBuildEveryComposeBuildService pins the producer to the
// old shard path's build set (#3002): the old path ran a bare compose build,
// building every service with a build: section, so make integration-images
// builds every one of them, and each runs the test-runner image a shard loads
// and checks under IT_PREBUILT=1. A new build: section fails here until the
// producer builds it and the shards are handed it.
func TestIntegrationImagesBuildEveryComposeBuildService(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Fatal("make not installed")
	}
	var compose struct {
		Services map[string]struct {
			Build any    `yaml:"build"`
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.integration.yml")), &compose); err != nil {
		t.Fatalf("parse docker-compose.integration.yml: %v", err)
	}
	var withBuild []string
	for name, svc := range compose.Services {
		if svc.Build != nil {
			withBuild = append(withBuild, name)
		}
	}
	if len(withBuild) == 0 {
		t.Fatal("docker-compose.integration.yml has no service with a build: section; the test-runner image must be built from it")
	}
	_, built := integrationImagesBuild(t, "IT_TEST_IMAGE=buildgates-it-test:1")
	for _, name := range withBuild {
		if !containsString(built, name) {
			t.Errorf("make integration-images builds %v but not compose service %q, which has a build: section; the old path built every such service", built, name)
		}
		if img := compose.Services[name].Image; !strings.Contains(img, "${IT_TEST_IMAGE") {
			t.Errorf("compose service %q has a build: section but image %q: a shard loads and checks only $IT_TEST_IMAGE, so it would run an image nobody handed it", name, img)
		}
	}
	for _, name := range built {
		if !containsString(withBuild, name) {
			t.Errorf("make integration-images builds %q, which has no build: section in docker-compose.integration.yml", name)
		}
	}

	cmd := exec.Command("make", "-n", "--no-print-directory", "IT_PROJECT=buildgates-it", "integration-test", "IT_PREBUILT=1", "IT_TEST_IMAGE=buildgates-it-test:1")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n integration-test IT_PREBUILT=1: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "buildgates-it-test:1") {
		t.Error("make integration-test IT_PREBUILT=1 does not check the loaded $IT_TEST_IMAGE")
	}
}

// TestIntegrationImagesShareShardTagSet pins one tag set for the producer and
// every shard (#3002): the producer builds the test-runner image without
// QUICBAAS_TEST_SHARD, so the tags it compiles must not depend on the shard,
// and both jobs must pass the same GO_BUILD_TAGS.
func TestIntegrationImagesShareShardTagSet(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Fatal("make not installed")
	}
	type step struct {
		Name string `yaml:"name"`
		Run  string `yaml:"run"`
	}
	type job struct {
		Env   map[string]string `yaml:"env"`
		Steps []step            `yaml:"steps"`
	}
	var wf struct {
		Env  map[string]string `yaml:"env"`
		Jobs map[string]job    `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	producer, shard := wf.Jobs["integration-test-image"], wf.Jobs["integration"]
	const passTags = `GO_BUILD_TAGS="$GO_BUILD_TAGS"`
	for _, jc := range []struct {
		name, make string
		j          job
	}{
		{"integration-test-image", "make integration-images", producer},
		{"integration", "make integration-test", shard},
	} {
		if v, ok := jc.j.Env["GO_BUILD_TAGS"]; ok && v != wf.Env["GO_BUILD_TAGS"] {
			t.Errorf("job %s sets GO_BUILD_TAGS=%q over the workflow's %q; the producer and the shards must share one tag set", jc.name, v, wf.Env["GO_BUILD_TAGS"])
		}
		found := false
		for _, s := range jc.j.Steps {
			if strings.Contains(s.Run, jc.make) {
				found = true
				if !strings.Contains(s.Run, passTags) {
					t.Errorf("job %s step %q runs %s without %s", jc.name, s.Name, jc.make, passTags)
				}
			}
		}
		if !found {
			t.Errorf("job %s has no step running %s", jc.name, jc.make)
		}
	}

	// #3518: the matrix is the integration-shards job's IT_SHARDS table.
	table, _ := integrationShards(t)
	var shards []string
	for _, e := range table {
		shards = append(shards, e.Shard)
	}
	if len(shards) == 0 {
		t.Fatal("the integration-shards job's IT_SHARDS lists no shard")
	}
	want, _ := integrationImagesBuild(t)
	for _, s := range shards {
		if got, _ := integrationImagesBuild(t, "QUICBAAS_TEST_SHARD="+s); got != want {
			t.Errorf("make integration-images QUICBAAS_TEST_SHARD=%s builds with tags %q, without a shard %q; the one image would carry the wrong set for that shard", s, got, want)
		}
	}
}

// TestIntegrationImagesHandoffGuards pins two review fixes (#3002): the
// test-runner pre-build fails on an empty package list instead of passing
// with nothing built, and the test-runner image is saved and uploaded only
// on the hosted runner, the one place make integration-images builds it.
// Since the two images build in parallel jobs (#3507), each hand-off is
// guarded on its own job's build, and the shards take the test-runner image
// only on the integration-test-image job's artifact output.
func TestIntegrationImagesHandoffGuards(t *testing.T) {
	src := readRepoFile(t, "test", "integration", "Dockerfile")
	if !strings.Contains(src, `if [ -z "$pkgs" ]; then`) || !strings.Contains(src, "exit 1; fi;") {
		t.Error("test/integration/Dockerfile's pre-build does not fail when go list finds no package")
	}

	const hosted = "runner.environment == 'github-hosted'"
	type step struct {
		ID   string         `yaml:"id"`
		Name string         `yaml:"name"`
		If   string         `yaml:"if"`
		Uses string         `yaml:"uses"`
		Run  string         `yaml:"run"`
		With map[string]any `yaml:"with"`
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []step `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	var saves, uploads int
	for _, s := range wf.Jobs["integration-test-image"].Steps {
		isSave := strings.Contains(s.Run, `docker save "$IT_TEST_IMAGE"`)
		isUpload := s.With["name"] == "integration-test-image-${{ github.run_attempt }}"
		if !isSave && !isUpload {
			continue
		}
		if isSave {
			saves++
		} else {
			uploads++
		}
		if !strings.Contains(s.If, hosted) {
			t.Errorf("integration-test-image step %q (%s) has if %q; it must carry %s, as the test-runner build does", s.Name, s.Uses, s.If, hosted)
		}
		if isSave && !strings.Contains(s.If, "steps.test-runner.outcome == 'success'") {
			t.Errorf("integration-test-image step %q has if %q; it must save the test-runner image only when this job built it", s.Name, s.If)
		}
	}
	if saves != 1 || uploads != 1 {
		t.Errorf("integration-test-image has %d test-runner save and %d upload steps; want one of each", saves, uploads)
	}

	// The node image's hand-off is guarded on its own build and on the
	// hosted runner, and waits on no test-runner step of its own job.
	nodeSaves := 0
	for _, s := range wf.Jobs["integration-image"].Steps {
		if s.ID != "save" {
			continue
		}
		nodeSaves++
		if !strings.Contains(s.If, "env.IT_BUILT == 'true'") || !strings.Contains(s.If, hosted) {
			t.Errorf("integration-image step %q has if %q; it must hand the node image over only when built, on %s", s.Name, s.If, hosted)
		}
		if strings.Contains(s.If, "steps.test-runner") {
			t.Errorf("integration-image step %q has if %q; the test-runner image builds in integration-test-image", s.Name, s.If)
		}
	}
	if nodeSaves != 1 {
		t.Errorf("integration-image has %d save steps; want one", nodeSaves)
	}

	// Each shard step that takes the test-runner image is guarded on the
	// integration-test-image job's artifact output.
	const testGuard = "needs.integration-test-image.outputs.artifact != ''"
	takes := 0
	for _, s := range wf.Jobs["integration"].Steps {
		if !strings.Contains(s.Name, "test-runner image") {
			continue
		}
		takes++
		if !strings.Contains(s.If, testGuard) || strings.Contains(s.If, "needs.integration-image.outputs.artifact") {
			t.Errorf("integration step %q has if %q; it must be guarded on %s alone", s.Name, s.If, testGuard)
		}
	}
	if takes == 0 {
		t.Error("integration has no step that takes the test-runner image")
	}
}

// dockerfileRuns returns each RUN instruction of a Dockerfile with its
// continuation lines joined.
func dockerfileRuns(src string) []string {
	var runs []string
	var cur []string
	for _, line := range strings.Split(src, "\n") {
		if cur == nil && !strings.HasPrefix(line, "RUN ") {
			continue
		}
		cur = append(cur, strings.TrimSuffix(strings.TrimSpace(line), "\\"))
		if !strings.HasSuffix(strings.TrimSpace(line), "\\") {
			runs = append(runs, strings.Join(cur, " "))
			cur = nil
		}
	}
	return runs
}

// TestIntegrationImagesStartFromHostedGoCache proves the integration node and
// test-runner image builds start from a Go build cache CI restores (#3481):
// every RUN that compiles seeds its cache from the `gocache` build context,
// which is empty by default (a scratch stage, overridden by IT_GOCACHE_DIR on
// both build paths), and the node image build's Go cache can be exported for
// CI to save.
func TestIntegrationImagesStartFromHostedGoCache(t *testing.T) {
	for _, df := range [][]string{
		{"build", "docker", "devcontainer", "Dockerfile"},
		{"test", "integration", "Dockerfile"},
	} {
		src := readRepoFile(t, df...)
		name := filepath.Join(df...)
		if !strings.Contains(src, "\nFROM scratch AS gocache\n") {
			t.Errorf("%s has no empty `FROM scratch AS gocache` stage for the gocache build context", name)
		}
		compiles := 0
		for _, run := range dockerfileRuns(src) {
			if !strings.Contains(run, "go build ") && !strings.Contains(run, "go test ") {
				continue
			}
			compiles++
			if !strings.Contains(run, "--mount=type=bind,from=gocache,target=/tmp/gocache-seed") || !regexp.MustCompile(`cp -an? /tmp/gocache-seed/\. `).MatchString(run) {
				t.Errorf("%s: a RUN that compiles does not seed its Go cache from the gocache context: %.120s", name, run)
			}
		}
		if compiles == 0 {
			t.Errorf("%s has no RUN that compiles", name)
		}
	}
	if src := readRepoFile(t, "build", "docker", "devcontainer", "Dockerfile"); !strings.Contains(src, "FROM scratch AS integration-gocache\nCOPY --from=integration-build /root/.cache/go-build/ /\n") {
		t.Error("the devcontainer Dockerfile has no integration-gocache stage exporting integration-build's Go cache")
	}

	// The default context is the seed directory, which holds its README alone.
	entries, err := os.ReadDir(filepath.Join(repoRoot, "build", "docker", "gocache-seed"))
	if err != nil {
		t.Fatalf("read the gocache seed directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "README.md" {
		t.Errorf("build/docker/gocache-seed holds %d entries; want README.md alone, so the default Go cache is empty", len(entries))
	}
	for file, want := range map[string]string{
		"build/docker/devcontainer/compose.yaml":          "gocache: ${IT_GOCACHE_DIR:-../gocache-seed}",
		"test/integration/docker-compose.integration.yml": "gocache: ${IT_GOCACHE_DIR:-../../build/docker/gocache-seed}",
		"Makefile": "--build-context gocache='$(IT_GOCACHE_DIR)'",
	} {
		if !strings.Contains(readRepoFile(t, strings.Split(file, "/")...), want) {
			t.Errorf("%s does not pass the gocache build context (%q)", file, want)
		}
	}
	mk := readRepoFile(t, "Makefile")
	if !strings.Contains(mk, "\nIT_GOCACHE_DIR ?= $(CURDIR)/build/docker/gocache-seed\nexport IT_GOCACHE_DIR\n") {
		t.Error("the Makefile does not default and export IT_GOCACHE_DIR")
	}
	if !strings.Contains(mk, "--target integration-gocache") || !strings.Contains(mk, "--output type=local,dest='$(IT_GOCACHE_OUT)'") {
		t.Error("make it-image-gocache does not export the integration-gocache stage to IT_GOCACHE_OUT")
	}
}

// TestIntegrationFixturesHandedOverOnce proves the fixture images of #3463
// are pulled once per run and handed to the shards: (a) the compose file reads
// each fixture's image from an IT_<SERVICE>_IMAGE variable that defaults to the
// digest-pinned ref; (b) make integration-images pulls and tags every fixture
// before its final build; (c) an IT_PREBUILT=1 shard points the variables at
// the handover tags, requires them loaded and starts the stack with --pull
// never, which a plain run does not; (d) CI saves the handover tags with the
// test-runner image; (e) a failed up -d ends the recipe before the prebuild
// and the health wait, so compose's own error is the shard's last word.
func TestIntegrationFixturesHandedOverOnce(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Fatal("make not installed")
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("make", append([]string{"--no-print-directory", "IT_PROJECT=buildgates-it"}, args...)...)
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	fixtureVar := map[string]string{
		"floci":           "IT_FLOCI_IMAGE",
		"minio":           "IT_MINIO_IMAGE",
		"azurite":         "IT_AZURITE_IMAGE",
		"fake-gcs-server": "IT_FAKE_GCS_IMAGE",
	}
	handoverTag := func(svc string) string { return "quicbaas-it-fixture-" + svc + ":handover" }

	tags := strings.Fields(run("-s", "it-fixture-tags"))
	var services []string
	for _, tag := range tags {
		svc, ok := strings.CutPrefix(tag, "quicbaas-it-fixture-")
		if svc, ok = strings.CutSuffix(svc, ":handover"); !ok {
			t.Fatalf("make it-fixture-tags prints %q; want quicbaas-it-fixture-<service>:handover", tag)
		}
		if _, known := fixtureVar[svc]; !known {
			t.Errorf("make it-fixture-tags names service %q, which has no compose image variable", svc)
		}
		services = append(services, svc)
	}
	if len(services) != len(fixtureVar) {
		t.Fatalf("make it-fixture-tags prints %q; want one handover tag for each of %d fixtures", tags, len(fixtureVar))
	}

	// (a) Each fixture image is an overridable variable whose default is
	// the digest-pinned ref.
	var doc struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.integration.yml")), &doc); err != nil {
		t.Fatalf("parse docker-compose.integration.yml: %v", err)
	}
	for _, svc := range services {
		want := regexp.MustCompile(`^\$\{` + fixtureVar[svc] + `:-[^@\s{}]+@sha256:[0-9a-f]{64}\}$`)
		if img := doc.Services[svc].Image; !want.MatchString(img) {
			t.Errorf("compose service %s image = %q; want ${%s:-<ref>@sha256:<digest>}", svc, img, fixtureVar[svc])
		}
	}

	// (b) integration-images pulls and tags every fixture before the build
	// that ends it.
	out := run("-n", "integration-images")
	build := strings.LastIndex(out, lastLine(out))
	loop := strings.Index(out, "for svc in "+strings.Join(services, " ")+";")
	for _, want := range []string{
		"for svc in " + strings.Join(services, " ") + ";",
		"config --images $svc",
		`docker pull -q "$ref"`,
		`docker tag "$ref" "` + handoverTag("$svc") + `"`,
	} {
		if i := strings.Index(out, want); i < 0 || i > build {
			t.Errorf("make -n integration-images does not run %q before its final build", want)
		}
	}
	if loop < 0 {
		t.Fatal("make -n integration-images does not loop over every fixture service")
	}

	// (c) A prebuilt shard runs the handover tags and pulls nothing; a plain
	// run keeps compose's pull.
	prebuilt := run("-n", "integration-test", "IT_PREBUILT=1")
	inspect := ""
	for line := range strings.SplitSeq(prebuilt, "\n") {
		if strings.Contains(line, "for img in ") {
			inspect = line
		}
	}
	for _, svc := range services {
		if !strings.Contains(inspect, `"`+handoverTag(svc)+`"`) {
			t.Errorf("make integration-test IT_PREBUILT=1 does not check that %s is loaded:\n%s", handoverTag(svc), inspect)
		}
		if !strings.Contains(prebuilt, fixtureVar[svc]+"="+handoverTag(svc)) {
			t.Errorf("make integration-test IT_PREBUILT=1 does not set %s to %s", fixtureVar[svc], handoverTag(svc))
		}
	}
	if !strings.Contains(prebuilt, `UP_PULL="--pull never"`) || !strings.Contains(prebuilt, "up -d $UP_PULL ") {
		t.Error("make integration-test IT_PREBUILT=1 does not start the stack with up -d --pull never")
	}
	plain := run("-n", "integration-test")
	if strings.Contains(plain, "--pull never") {
		t.Error("make integration-test without IT_PREBUILT holds --pull never; a pool shard must pull its fixtures")
	}

	// (d) CI hands the fixtures over in the test-runner image's archive.
	type step struct {
		Run string `yaml:"run"`
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []step `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	saves := false
	for _, s := range wf.Jobs["integration-test-image"].Steps {
		if strings.Contains(s.Run, `docker save "$IT_TEST_IMAGE"`) {
			saves = strings.Contains(s.Run, "$(make -s it-fixture-tags)") &&
				strings.Contains(s.Run, `docker save "$IT_TEST_IMAGE" "${fixtures[@]}"`)
		}
	}
	if !saves {
		t.Error(`integration-test-image does not docker save the handover tags of make -s it-fixture-tags with "$IT_TEST_IMAGE"`)
	}

	// (e) up -d's status is checked before the prebuild runs.
	for _, dry := range []string{prebuilt, plain} {
		upLine := strings.Index(dry, " up -d $UP_PULL ")
		prebuild := strings.Index(dry, "QUICBAAS_PREBUILD_ONLY=1")
		if upLine < 0 || prebuild < upLine {
			t.Error("make integration-test does not run up -d before the prebuild")
			continue
		}
		start := strings.LastIndexByte(dry[:upLine], '\n') + 1
		end := upLine + strings.IndexByte(dry[upLine:], '\n')
		if line := strings.TrimSpace(dry[start:end]); !strings.HasPrefix(line, "if ! ") || !strings.Contains(line, "then echo") || !strings.HasSuffix(line, "exit 1; fi; \\") {
			t.Error("make integration-test does not fail on a failed up -d before the prebuild")
		}
	}
}
