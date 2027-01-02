package buildgates

// The 3-node deployment proof (`make integration-test-cluster-failover`) runs
// only on a Docker host. These gates hold its shape from the files alone: the
// cluster nodes run one image built once with the release version compiled
// in, and the failover target stops the leader the first proof test recorded
// before the second one checks the survivors.

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var clusterNodeServices = []string{"quicbaas-node1", "quicbaas-node2", "quicbaas-node3", "quicbaas-node4"}

func readRepoFile(t *testing.T, parts ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(append([]string{repoRoot}, parts...)...))
	if err != nil {
		t.Fatalf("read %s: %v", filepath.Join(parts...), err)
	}
	return string(raw)
}

// TestClusterComposeNodesRunOneImage: every cluster node runs the one image
// node1 builds, tagged by QUICBAAS_CLUSTER_IMAGE, so the four nodes cannot
// run four separately built images.
func TestClusterComposeNodesRunOneImage(t *testing.T) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.cluster.yml")), &doc); err != nil {
		t.Fatalf("decode docker-compose.cluster.yml: %v", err)
	}
	services, ok := doc["services"].(map[string]any)
	if !ok {
		t.Fatal("docker-compose.cluster.yml has no services map")
	}

	var image string
	var builders []string
	for _, name := range clusterNodeServices {
		svc, ok := services[name].(map[string]any)
		if !ok {
			t.Fatalf("service %s is missing", name)
		}
		img, _ := svc["image"].(string)
		if img == "" {
			t.Errorf("%s sets no image", name)
		} else if !strings.Contains(img, "QUICBAAS_CLUSTER_IMAGE") {
			t.Errorf("%s image %q is not taken from QUICBAAS_CLUSTER_IMAGE", name, img)
		}
		if image == "" {
			image = img
		} else if img != image {
			t.Errorf("%s runs image %q, node1 runs %q: the nodes must run one image", name, img, image)
		}

		build, hasBuild := svc["build"]
		if !hasBuild {
			if svc["pull_policy"] != "never" {
				t.Errorf("%s has no build and must set pull_policy: never, got %v", name, svc["pull_policy"])
			}
			continue
		}
		builders = append(builders, name)
		buildMap, _ := build.(map[string]any)
		args, _ := buildMap["args"].(map[string]any)
		for _, arg := range []string{"QUICBAAS_VERSION", "GIT_COMMIT"} {
			if _, ok := args[arg]; !ok {
				t.Errorf("%s build.args does not pass %s", name, arg)
			}
		}
	}
	if len(builders) != 1 || builders[0] != "quicbaas-node1" {
		t.Errorf("only quicbaas-node1 may build the image, builders are %v", builders)
	}
}

// TestClusterNodeImageCarriesTheVersion: the node image compiles the release
// version and commit into quicbaasd, on the coverage and the plain build.
func TestClusterNodeImageCarriesTheVersion(t *testing.T) {
	src := readRepoFile(t, "test", "integration", "Dockerfile.node")
	for _, arg := range []string{"ARG QUICBAAS_VERSION", "ARG GIT_COMMIT"} {
		if !strings.Contains(src, arg) {
			t.Errorf("Dockerfile.node does not declare %s", arg)
		}
	}

	joined := strings.ReplaceAll(src, "\\\n", " ")
	builds := 0
	for _, segment := range strings.Split(joined, "go build")[1:] {
		end := strings.Index(segment, "-o bin/")
		if end < 0 || !strings.HasPrefix(segment[end:], "-o bin/quicbaasd ") {
			continue
		}
		builds++
		cmd := segment[:end]
		for _, flag := range []string{
			"pkg/version.Version=${QUICBAAS_VERSION}",
			"pkg/version.GitCommit=${GIT_COMMIT}",
		} {
			if !strings.Contains(cmd, flag) {
				t.Errorf("quicbaasd build %d does not set %s", builds, flag)
			}
		}
	}
	if builds != 2 {
		t.Errorf("Dockerfile.node has %d quicbaasd builds, want 2 (coverage and plain)", builds)
	}
}

// TestClusterFailoverTargetStopsTheLeader: the failover target runs the
// formation proof, stops the leader it recorded, then checks the survivors.
func TestClusterFailoverTargetStopsTheLeader(t *testing.T) {
	const target = "integration-test-cluster-failover:"
	makefile := readRepoFile(t, "Makefile")
	start := strings.Index(makefile, "\n"+target)
	if start < 0 {
		t.Fatalf("Makefile has no %s target", target)
	}
	recipe := makefile[start+1+len(target):]
	if end := strings.Index(recipe, "\n\n"); end >= 0 {
		recipe = recipe[:end]
	}

	pos := 0
	for _, step := range []string{
		"$(GOCMD) run ./test/integration/certfixture/cmd test/integration/cluster-certs",
		"up -d quicbaas-node1 quicbaas-node2 quicbaas-node3",
		"-tags 'integration deployment_proof'",
		"-run '^TestDeploymentProof_OneBuildFormsAndServes$$'",
		"stop quicbaas-node$$DEPLOYMENT_PROOF_LEADER_NODE_ID",
		"-run '^TestDeploymentProof_AfterLeaderStop$$'",
	} {
		i := strings.Index(recipe[pos:], step)
		if i < 0 {
			t.Errorf("%s recipe lacks %q after the previous step", target, step)
			continue
		}
		pos += i + len(step)
	}
	for _, env := range []string{"QUICBAAS_EXPECTED_VERSION", "QUICBAAS_DEPLOYMENT_PROOF_STATE", "QUICBAAS_CLUSTER_IMAGE"} {
		if !strings.Contains(recipe, env) {
			t.Errorf("%s recipe does not set %s", target, env)
		}
	}
	// The proof compares the nodes' commit with this checkout's.
	if !strings.Contains(recipe, `export QUICBAAS_EXPECTED_COMMIT="$(GIT_COMMIT)";`) {
		t.Errorf("%s recipe does not export QUICBAAS_EXPECTED_COMMIT=\"$(GIT_COMMIT)\"", target)
	}
	if strings.Contains(recipe, "http://localhost:") {
		t.Errorf("%s recipe exports a plain http:// node URL; the REST listeners are TLS-only", target)
	}
	for _, s := range []string{
		"https://localhost:$${NODE1_HTTP##*:}",
		"https://localhost:$${NODE2_HTTP##*:}",
		"https://localhost:$${NODE3_HTTP##*:}",
		"QUICBAAS_INTEGRATION_CA_FILE=\"$$ABS_CLUSTER_DIR/cluster-certs/ca.crt\"",
	} {
		if !strings.Contains(recipe, s) {
			t.Errorf("%s recipe lacks %q", target, s)
		}
	}
}

// TestClusterFailoverTargetLogsInAsTheFixtureAdmin checks that the deployment
// proof logs in as the fixture admin the cluster nodes bind, before its first
// phase runs.
func TestClusterFailoverTargetLogsInAsTheFixtureAdmin(t *testing.T) {
	const target = "integration-test-cluster-failover:"
	makefile := readRepoFile(t, "Makefile")
	start := strings.Index(makefile, "\n"+target)
	if start < 0 {
		t.Fatalf("Makefile has no %s target", target)
	}
	recipe := makefile[start+1+len(target):]
	if end := strings.Index(recipe, "\n\n"); end >= 0 {
		recipe = recipe[:end]
	}

	formation := strings.Index(recipe, "-run '^TestDeploymentProof_OneBuildFormsAndServes$$'")
	if formation < 0 {
		t.Fatalf("%s recipe does not run TestDeploymentProof_OneBuildFormsAndServes", target)
	}
	for _, export := range []string{
		`export QUICBAAS_TEST_PIV_CERT="$$ABS_CLUSTER_DIR/cluster-certs/admin.crt";`,
		`export QUICBAAS_TEST_PIV_KEY="$$ABS_CLUSTER_DIR/cluster-certs/admin.key";`,
		`export QUICBAAS_TEST_PIV_CA="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt";`,
		`export QUICBAAS_TEST_CERTS_DIR="$$ABS_CLUSTER_DIR/cluster-certs";`,
	} {
		i := strings.Index(recipe, export)
		if i < 0 {
			t.Errorf("%s recipe lacks %s", target, export)
			continue
		}
		if i > formation {
			t.Errorf("%s recipe runs the formation phase before %s", target, export)
		}
	}
}

// TestClusterFailoverTargetReadsTheStateAsData pins that the failover recipe
// reads only the leader's node ID from the Go-written state file and checks
// it, rather than running the file (unquoted paths included) as shell.
func TestClusterFailoverTargetReadsTheStateAsData(t *testing.T) {
	const target = "integration-test-cluster-failover:"
	makefile := readRepoFile(t, "Makefile")
	start := strings.Index(makefile, "\n"+target)
	if start < 0 {
		t.Fatalf("Makefile has no %s target", target)
	}
	recipe := makefile[start+1+len(target):]
	if end := strings.Index(recipe, "\n\n"); end >= 0 {
		recipe = recipe[:end]
	}
	if strings.Contains(recipe, `. "$$STATE_FILE"`) {
		t.Errorf("%s recipe sources the state file as shell", target)
	}
	for _, want := range []string{
		`sed -n 's/^DEPLOYMENT_PROOF_LEADER_NODE_ID=//p' "$$STATE_FILE"`,
		`case "$$DEPLOYMENT_PROOF_LEADER_NODE_ID" in 1|2|3) ;;`,
		`stop quicbaas-node$$DEPLOYMENT_PROOF_LEADER_NODE_ID`,
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("%s recipe lacks %s", target, want)
		}
	}
}

// failoverFakeDocker logs its arguments and answers the compose calls of the
// failover recipe. FAIL_STEP names the step that fails.
const failoverFakeDocker = `#!/bin/bash
printf '%s\n' "$*" >>"$FAKE_DOCKER_LOG"
case " $* " in
*" port "*) echo "0.0.0.0:32768" ;;
*" ps "*) echo "fake ps output" ;;
*" logs "*) echo "fake log of ${*: -1}" ;;
*" up "*) [ "$FAIL_STEP" != up ] || exit 9 ;;
*" stop "*) [ "$FAIL_STEP" != stop ] || exit 9 ;;
esac
`

// failoverFakeGo answers the fixture generator and the two proof phases; the
// formation phase records node 2 as the leader.
const failoverFakeGo = `#!/bin/bash
case "$*" in
*OneBuildFormsAndServes*)
	[ "$FAIL_STEP" != formation ] || exit 3
	echo "DEPLOYMENT_PROOF_LEADER_NODE_ID=2" >"$QUICBAAS_DEPLOYMENT_PROOF_STATE"
	;;
*AfterLeaderStop*) [ "$FAIL_STEP" != survivors ] || exit 4 ;;
esac
`

const failoverFakeWait = `#!/bin/bash
[ "$FAIL_STEP" != unseal ] || exit 1
`

// TestClusterFailoverTargetPrintsNodeLogsOnFailure runs the failover recipe
// with a fake docker and go, one failing step at a time: a failed proof prints
// the container list and the last 200 log lines of each node before the
// cleanup removes them, and exits with the code of the step that failed. A
// proof that passes prints none.
func TestClusterFailoverTargetPrintsNodeLogsOnFailure(t *testing.T) {
	const passphrase = "WAIT_STACK_SEAL_PASSPHRASE="
	out, err := exec.CommandContext(t.Context(), "make", "-n", "--no-print-directory", "-C", repoRoot,
		"integration-test-cluster-failover", "DOCKER_COMPOSE=docker compose", "GOCMD=go").CombinedOutput()
	if err != nil {
		t.Fatalf("make -n integration-test-cluster-failover: %v\n%s", err, out)
	}
	recipe := string(out)
	_, secret, ok := strings.Cut(recipe, passphrase)
	if !ok {
		t.Fatalf("the recipe does not set %s", passphrase)
	}
	secret, _, _ = strings.Cut(secret, " ")

	for _, tc := range []struct {
		failStep string
		wantCode int
	}{
		{"up", 1},
		{"unseal", 1},
		{"formation", 3},
		{"stop", 1},
		{"survivors", 4},
		{"none", 0},
	} {
		t.Run(tc.failStep, func(t *testing.T) {
			binDir, workDir := t.TempDir(), t.TempDir()
			dockerLog := filepath.Join(binDir, "docker.log")
			script := filepath.Join(binDir, "recipe.sh")
			if err := os.MkdirAll(filepath.Join(workDir, "test", "integration"), 0o755); err != nil {
				t.Fatalf("create the work directory: %v", err)
			}
			for path, body := range map[string]string{
				filepath.Join(binDir, "docker"):                                failoverFakeDocker,
				filepath.Join(binDir, "go"):                                    failoverFakeGo,
				filepath.Join(workDir, "test", "integration", "wait_stack.sh"): failoverFakeWait,
				script: recipe,
			} {
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatalf("write %s: %v", path, err)
				}
			}

			cmd := exec.CommandContext(t.Context(), "bash", script)
			cmd.Dir = workDir
			cmd.Env = []string{
				"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
				"HOME=" + binDir,
				"FAKE_DOCKER_LOG=" + dockerLog,
				"FAIL_STEP=" + tc.failStep,
			}
			output, err := cmd.CombinedOutput()
			code := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatalf("run the recipe: %v", err)
			}
			if code != tc.wantCode {
				t.Errorf("exit code %d, want %d\n%s", code, tc.wantCode, output)
			}
			if strings.Contains(string(output), secret) {
				t.Errorf("the recipe prints the seal passphrase")
			}

			raw, err := os.ReadFile(dockerLog)
			if err != nil {
				t.Fatalf("read the docker log: %v", err)
			}
			calls := string(raw)
			up := strings.Index(calls, " up -d")
			down := strings.LastIndex(calls, " down ")
			if up < 0 || down < up {
				t.Fatalf("the recipe does not clean up after the nodes start:\n%s", calls)
			}
			if tc.wantCode == 0 {
				if strings.Contains(calls, " logs ") {
					t.Errorf("a proof that passes prints node logs:\n%s", calls)
				}
				return
			}
			want := map[string]string{" ps -a\n": "fake ps output"}
			for _, node := range clusterNodeServices[:3] {
				want[" logs --no-color --tail=200 "+node+"\n"] = "fake log of " + node
			}
			for call, wantLine := range want {
				if i := strings.Index(calls, call); i < up || i > down {
					t.Errorf("docker compose%q does not run between up and the cleanup:\n%s", call, calls)
				}
				if !strings.Contains(string(output), wantLine) {
					t.Errorf("the output lacks %q:\n%s", wantLine, output)
				}
			}
		})
	}
}

// clusterTargetRecipe returns the recipe of the Makefile target named target
// (with its trailing colon), up to the first blank line.
func clusterTargetRecipe(t *testing.T, target string) string {
	t.Helper()
	makefile := readRepoFile(t, "Makefile")
	start := strings.Index(makefile, "\n"+target)
	if start < 0 {
		t.Fatalf("Makefile has no %s target", target)
	}
	recipe := makefile[start+1+len(target):]
	if end := strings.Index(recipe, "\n\n"); end >= 0 {
		recipe = recipe[:end]
	}
	return recipe
}

// TestClusterComposeHealthchecksVerifyTLS pins that the cluster stack's
// healthchecks speak the TLS the nodes serve, verified against the fixture CA
// and never with verification switched off.
func TestClusterComposeHealthchecksVerifyTLS(t *testing.T) {
	compose := readRepoFile(t, "test", "integration", "docker-compose.cluster.yml")
	checked := 0
	for _, line := range strings.Split(compose, "\n") {
		if !strings.Contains(line, "localhost:8080") {
			continue
		}
		checked++
		if !strings.Contains(line, "https://localhost:8080") {
			t.Errorf("docker-compose.cluster.yml probes without TLS: %s", strings.TrimSpace(line))
		}
		if !strings.Contains(line, `"--cacert", "/etc/quicbaas/certs/ca.crt"`) {
			t.Errorf("docker-compose.cluster.yml probes without the fixture CA: %s", strings.TrimSpace(line))
		}
		if strings.Contains(line, `"-k"`) || strings.Contains(line, "--insecure") {
			t.Errorf("docker-compose.cluster.yml probes with verification off: %s", strings.TrimSpace(line))
		}
	}
	if checked < 4 {
		t.Errorf("docker-compose.cluster.yml has %d localhost:8080 healthchecks, want 4", checked)
	}
}

// TestClusterTargetsUseHTTPS pins that the other targets on the TLS cluster
// stack generate its fixture certificates before the stack starts and reach
// the nodes over HTTPS.
func TestClusterTargetsUseHTTPS(t *testing.T) {
	const certfixture = "$(GOCMD) run ./test/integration/certfixture/cmd test/integration/cluster-certs"
	for _, target := range []string{"integration-test-cluster:", "integration-test-cluster-scheduler:"} {
		recipe := clusterTargetRecipe(t, target)
		if strings.Contains(recipe, "http://localhost:") {
			t.Errorf("%s recipe reaches a node over plain HTTP", target)
		}
		certs := strings.Index(recipe, certfixture)
		up := strings.Index(recipe, " up -d")
		if certs < 0 {
			t.Errorf("%s recipe does not generate the fixture certificates", target)
		} else if up >= 0 && certs > up {
			t.Errorf("%s recipe starts the stack before generating the fixture certificates", target)
		}
		for _, export := range []string{
			`export QUICBAAS_INTEGRATION_CA_FILE="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt";`,
			`export QUICBAAS_TEST_CERTS_DIR="$$ABS_CLUSTER_DIR/cluster-certs";`,
		} {
			if !strings.Contains(recipe, export) {
				t.Errorf("%s recipe lacks %s", target, export)
			}
		}
	}
}

// TestClusterConfigBindsTheFixtureAdmin checks that every cluster node binds
// the fixture admin certificate to the system admin.
func TestClusterConfigBindsTheFixtureAdmin(t *testing.T) {
	var config map[string]any
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "quicbaas-cluster.yaml")), &config); err != nil {
		t.Fatalf("parse quicbaas-cluster.yaml: %v", err)
	}
	auth, ok := config["auth"].(map[string]any)
	if !ok {
		t.Fatalf("quicbaas-cluster.yaml has no auth block")
	}
	const want = "/etc/quicbaas/certs/admin.crt"
	if got := auth["bootstrap_admin_piv_cert_path"]; got != want {
		t.Errorf("auth.bootstrap_admin_piv_cert_path = %v, want %s", got, want)
	}
}

// TestClusterConfigEnablesFixturePIVLogin pins the iam.piv_login block the
// cluster proof logs in through: without it /api/v1/iam/login/piv answers 401
// and the proof's first authenticated call fails.
func TestClusterConfigEnablesFixturePIVLogin(t *testing.T) {
	var config map[string]any
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "quicbaas-cluster.yaml")), &config); err != nil {
		t.Fatalf("parse quicbaas-cluster.yaml: %v", err)
	}
	iam, ok := config["iam"].(map[string]any)
	if !ok {
		t.Fatalf("quicbaas-cluster.yaml has no iam block")
	}
	piv, ok := iam["piv_login"].(map[string]any)
	if !ok {
		t.Fatalf("quicbaas-cluster.yaml has no iam.piv_login block")
	}
	if got := piv["enabled"]; got != true {
		t.Errorf("iam.piv_login.enabled = %v, want true", got)
	}
	security, ok := config["security"].(map[string]any)
	if !ok {
		t.Fatalf("quicbaas-cluster.yaml has no security block")
	}
	if got := security["tls_ca_file"]; got != "/etc/quicbaas/certs/ca.crt" {
		t.Errorf("security.tls_ca_file = %v, want /etc/quicbaas/certs/ca.crt", got)
	}
	if got := piv["allow_unattested"]; got != true {
		t.Errorf("iam.piv_login.allow_unattested = %v, want true", got)
	}
}

// TestClusterConfigServesTheSealedWindowOnEveryInterface: a node starts sealed
// and the deployment proof unseals it through its published port, so the
// sealed window must listen beyond the container's loopback. The YAML file has
// to say so: quicbaasd reads QUICBAAS_SERVER_SEALED_BIND_HOST only when the
// file has the key.
func TestClusterConfigServesTheSealedWindowOnEveryInterface(t *testing.T) {
	var config map[string]any
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "quicbaas-cluster.yaml")), &config); err != nil {
		t.Fatalf("parse quicbaas-cluster.yaml: %v", err)
	}
	server, ok := config["server"].(map[string]any)
	if !ok {
		t.Fatalf("quicbaas-cluster.yaml has no server block")
	}
	if got := server["sealed_bind_host"]; got != "0.0.0.0" {
		t.Errorf("server.sealed_bind_host = %v, want 0.0.0.0: a published port cannot reach a sealed node on loopback", got)
	}
}

// TestClusterProofKeepsTheTenantForTheNextPhase checks that the formation
// phase keeps its tenant and hands its tenant operator to the leader-stop
// phase, which runs as another go test process.
func TestClusterProofKeepsTheTenantForTheNextPhase(t *testing.T) {
	mainTest := readRepoFile(t, "test", "integration", "cluster", "main_test.go")
	keep := strings.Index(mainTest, "keepDataPlaneTenants")
	if keep < 0 {
		t.Fatalf("cluster main_test.go has no keepDataPlaneTenants")
	}
	release := strings.Index(mainTest, "helpers.ReleaseDataPlaneTenants()")
	if release < 0 {
		t.Fatalf("cluster main_test.go does not call helpers.ReleaseDataPlaneTenants()")
	}
	if keep > release {
		t.Errorf("cluster main_test.go releases the tenants before it checks keepDataPlaneTenants")
	}

	proof := readRepoFile(t, "test", "integration", "cluster", "deployment_proof_test.go")
	for _, s := range []string{
		"keepDataPlaneTenants = true",
		"helpers.ExportTenantOperator(",
		"helpers.AdoptTenantOperator(",
	} {
		if !strings.Contains(proof, s) {
			t.Errorf("deployment_proof_test.go lacks %s", s)
		}
	}
}

// TestClusterImageTagIsPerRun guards that every QUICBAAS_CLUSTER_IMAGE export
// in the Makefile carries RUN_ID_SLUG, so concurrent checkouts on one host
// never share (and run) one another's cluster node image.
func TestClusterImageTagIsPerRun(t *testing.T) {
	const export = "export QUICBAAS_CLUSTER_IMAGE="
	const want = `export QUICBAAS_CLUSTER_IMAGE="quicbaas-cluster-node:$(VERSION)-$(RUN_ID_SLUG)";`
	makefile := readRepoFile(t, "Makefile")
	n := 0
	for _, line := range strings.Split(makefile, "\n") {
		i := strings.Index(line, export)
		if i < 0 {
			continue
		}
		n++
		if !strings.HasPrefix(line[i:], want) {
			t.Errorf("Makefile exports a cluster image without RUN_ID_SLUG: %s", strings.TrimSpace(line))
		}
	}
	if n < 3 {
		t.Errorf("Makefile has %d QUICBAAS_CLUSTER_IMAGE exports; want one in each of the 3 cluster targets", n)
	}
}

// TestClusterComposeNodesShareOneTrustDomain guards that every cluster node
// sets QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN, all to one value: first-boot IAM
// bootstrap under TLS fails with ErrNoSPIFFETrustDomain without it.
func TestClusterComposeNodesShareOneTrustDomain(t *testing.T) {
	const key = "QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN="
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "test", "integration", "docker-compose.cluster.yml")), &doc); err != nil {
		t.Fatalf("decode docker-compose.cluster.yml: %v", err)
	}
	services, ok := doc["services"].(map[string]any)
	if !ok {
		t.Fatal("docker-compose.cluster.yml has no services map")
	}
	domain := ""
	for _, name := range clusterNodeServices {
		svc, ok := services[name].(map[string]any)
		if !ok {
			t.Fatalf("service %s is missing", name)
		}
		got := ""
		list, _ := svc["environment"].([]any)
		for _, e := range list {
			if s, ok := e.(string); ok && strings.HasPrefix(s, key) {
				got = strings.TrimPrefix(s, key)
			}
		}
		if got == "" {
			t.Errorf("%s environment does not set %s", name, key)
			continue
		}
		if domain == "" {
			domain = got
		}
		if got != domain {
			t.Errorf("%s sets trust domain %q; the other nodes set %q", name, got, domain)
		}
	}
}

// TestClusterDeploymentProofAuthenticatesAndPinsTheCommit guards that the
// deployment proof reads /api/v1/cluster/status (admin:topology) as the system
// administrator, not anonymously, and requires the nodes to report this
// checkout's commit (QUICBAAS_EXPECTED_COMMIT).
func TestClusterDeploymentProofAuthenticatesAndPinsTheCommit(t *testing.T) {
	src := readRepoFile(t, "test", "integration", "cluster", "deployment_proof_test.go")
	for _, want := range []string{
		`"QUICBAAS_EXPECTED_COMMIT"`,
		"newClusterPrincipalsRESTClient(t, deploymentProofRequestTimeout)",
		"func dpStatus(ctx context.Context, client *http.Client, url string)",
		`dpGetJSON(ctx, client, url+"/api/v1/cluster/status"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("deployment_proof_test.go lacks %q", want)
		}
	}
}

type nightlyJob struct {
	If    string   `yaml:"if"`
	Needs []string `yaml:"needs"`
	Steps []struct {
		If   string         `yaml:"if"`
		Uses string         `yaml:"uses"`
		Run  string         `yaml:"run"`
		With map[string]any `yaml:"with"`
	} `yaml:"steps"`
}

func readNightlyJobs(t *testing.T) map[string]nightlyJob {
	t.Helper()
	var wf struct {
		Jobs map[string]nightlyJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github", "workflows", "nightly.yml")), &wf); err != nil {
		t.Fatalf("parse nightly.yml: %v", err)
	}
	if len(wf.Jobs) == 0 {
		t.Fatal("nightly.yml has no jobs")
	}
	return wf.Jobs
}

// TestDeploymentProofRunsNightly: the nightly workflow runs the 3-node
// deployment proof on every schedule and dispatch, fails the job when the
// target fails, and keeps the log whether it passed or failed.
func TestDeploymentProofRunsNightly(t *testing.T) {
	jobs := readNightlyJobs(t)
	job, ok := jobs["deployment-proof"]
	if !ok {
		t.Fatal("nightly.yml has no deployment-proof job")
	}
	if job.If != "" {
		t.Errorf("deployment-proof runs only when %q; it must run on every schedule and dispatch", job.If)
	}
	run, upload := -1, -1
	for i, step := range job.Steps {
		if strings.Contains(step.Run, "make integration-test-cluster-failover") {
			run = i
			if !strings.Contains(step.Run, "set -o pipefail") {
				t.Errorf("the proof step lacks set -o pipefail, so tee hides a failed proof")
			}
			if !strings.Contains(step.Run, "tee deployment-proof.log") {
				t.Errorf("the proof step does not tee its output to deployment-proof.log")
			}
		}
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			upload = i
			if step.If != "always()" {
				t.Errorf("the upload step's if is %q, want always()", step.If)
			}
			if path, _ := step.With["path"].(string); !strings.Contains(path, "deployment-proof.log") {
				t.Errorf("the upload step's path %q does not keep deployment-proof.log", path)
			}
		}
	}
	if run < 0 {
		t.Fatal("deployment-proof has no step running make integration-test-cluster-failover")
	}
	if upload < run {
		t.Errorf("no upload-artifact step after the proof step keeps deployment-proof.log")
	}
}

// TestNightlyFailureIssueNeedsEveryJob: a failed nightly job is never
// silent, because failure-issue needs every other job.
func TestNightlyFailureIssueNeedsEveryJob(t *testing.T) {
	jobs := readNightlyJobs(t)
	issue, ok := jobs["failure-issue"]
	if !ok {
		t.Fatal("nightly.yml has no failure-issue job")
	}
	needs := make(map[string]bool, len(issue.Needs))
	for _, name := range issue.Needs {
		needs[name] = true
	}
	for name := range jobs {
		if name == "failure-issue" {
			continue
		}
		if !needs[name] {
			t.Errorf("failure-issue does not need %s, so its failure opens no issue", name)
		}
	}
}
