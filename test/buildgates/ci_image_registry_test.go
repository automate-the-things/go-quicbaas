package buildgates

import (
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// registryEnvRead marks a step that hands the image registry to its script.
const registryEnvRead = "CI_IMAGE_REGISTRY: ${{"

// registrySecretLine is the one form a read of the image registry may take:
// the repository secret, which the runner masks in the log, and which a
// GitHub-hosted runner does not receive. The mask steps still read it.
const registrySecretLine = "CI_IMAGE_REGISTRY: ${{ runner.environment != 'github-hosted' && secrets.CI_IMAGE_REGISTRY || '' }}"

// registryVarRead is the registry read from an Actions variable, which the log
// prints unmasked. It is assembled so no file holds the forbidden form.
const registryVarRead = "vars" + ".CI_IMAGE_REGISTRY"

// registryPullSteps is the registry pull steps, one in each job that builds
// the toolchain image (lint, lint-secure-analyzer, lint-vet, image,
// lint-gates, unit, coverage, unit-pass, integration-shards).
const registryPullSteps = 9

const (
	registryPullStep = "Pull the toolchain image from the registry cache"
	// registryPushStep and registryPushVerb are the #2503 push step and the v4
	// verb it ran; ci-image-cache.sh v5 has no push verb (toolchain-image.yml
	// publishes), so neither may come back.
	registryPushStep = "Push the toolchain image to the registry cache"
	registryPushVerb = "ci-image-cache.sh push"
	// ghcrTokenLine is the v1.77 pull step's token: the job's GITHUB_TOKEN on
	// github.com only.
	ghcrTokenLine = "GHCR_TOKEN: ${{ github.server_url == 'https://github.com' && secrets.GITHUB_TOKEN || '' }}   # v1.77: packages: read"
)

// registryStepProblems lists what is wrong with how ci.yml's steps read the
// image registry and pull the toolchain image. Every step that reads the
// registry takes it from the secret in the runner-gated form; the three pull
// steps carry the template v1.77 text (id tcache, the GHCR_TOKEN line, no
// CI_IMAGE_REGISTRY); no push step or push verb is left.
func registryStepProblems(body string) []string {
	var problems []string
	if strings.Contains(body, registryVarRead) {
		problems = append(problems, "the workflow reads the image registry from an Actions variable, which the log prints unmasked")
	}
	problems = append(problems, pushStepProblems(body)...)
	jobs := body
	if i := strings.Index(body, "\njobs:\n"); i >= 0 {
		jobs = body[i:]
	}
	pullSteps := 0
	for _, step := range ciSteps(jobs) {
		name := stepName(step)
		if strings.Contains(step, registryEnvRead) && !hasTrimmedLine(step, registrySecretLine) {
			problems = append(problems, fmt.Sprintf("step %q reads the image registry without the line %q", name, registrySecretLine))
		}
		if name != registryPullStep {
			continue
		}
		pullSteps++
		if !hasTrimmedLine(step, "id: tcache") {
			problems = append(problems, fmt.Sprintf("pull step %d lacks the line %q", pullSteps, "id: tcache"))
		}
		if !hasTrimmedLine(step, ghcrTokenLine) {
			problems = append(problems, fmt.Sprintf("pull step %d lacks the line %q", pullSteps, ghcrTokenLine))
		}
		if strings.Contains(step, "CI_IMAGE_REGISTRY:") {
			problems = append(problems, fmt.Sprintf("pull step %d carries a CI_IMAGE_REGISTRY env line the v1.77 template lacks", pullSteps))
		}
	}
	if pullSteps != registryPullSteps {
		problems = append(problems, fmt.Sprintf("%d %q steps, want %d", pullSteps, registryPullStep, registryPullSteps))
	}
	return problems
}

// pushStepProblems lists the v4 push step or verb left in a workflow body.
func pushStepProblems(body string) []string {
	var problems []string
	if strings.Contains(body, registryPushStep) {
		problems = append(problems, fmt.Sprintf("a step is named %q; v5 has no push verb", registryPushStep))
	}
	if strings.Contains(body, registryPushVerb) {
		problems = append(problems, fmt.Sprintf("the workflow runs %q; v5 refuses that verb", registryPushVerb))
	}
	return problems
}

// tcachePermissionProblems lists the ci.yml jobs with a step `id: tcache`
// whose job-level permissions do not grant `packages: read`, which the pull
// step's GITHUB_TOKEN needs for ghcr.io.
func tcachePermissionProblems(b []byte) ([]string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, fmt.Errorf("empty document")
	}
	jobs := mapValue(doc.Content[0], "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("no jobs mapping")
	}
	var problems []string
	withTcache := 0
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		id, job := jobs.Content[i].Value, jobs.Content[i+1]
		steps := mapValue(job, "steps")
		if steps == nil || steps.Kind != yaml.SequenceNode {
			continue
		}
		has := false
		for _, s := range steps.Content {
			if v := mapValue(s, "id"); v != nil && v.Value == "tcache" {
				has = true
			}
		}
		if !has {
			continue
		}
		withTcache++
		if v := mapValue(mapValue(job, "permissions"), "packages"); v == nil || v.Value != "read" {
			problems = append(problems, fmt.Sprintf("job %q pulls the toolchain image (id: tcache) without permissions.packages: read", id))
		}
	}
	if withTcache == 0 {
		problems = append(problems, "no job has a step with id: tcache")
	}
	return problems, nil
}

// hasTrimmedLine reports whether one of text's lines, trimmed, equals want.
func hasTrimmedLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// replaceAfter replaces the first old after the first anchor in body.
func replaceAfter(body, anchor, old, repl string) string {
	i := strings.Index(body, anchor)
	if i < 0 {
		return body
	}
	return body[:i] + strings.Replace(body[i:], old, repl, 1)
}

func TestWorkflowsReadTheImageRegistryFromASecret(t *testing.T) {
	for _, p := range registryStepProblems(readFile(t, ciWorkflowPath)) {
		t.Errorf("%s: %s", ciWorkflowPath, p)
	}
	for _, path := range workflowFiles(t) {
		body := readFile(t, path)
		if strings.Contains(body, registryVarRead) {
			t.Errorf("%s reads the image registry from an Actions variable; it is an Actions secret", path)
		}
		for _, p := range pushStepProblems(body) {
			t.Errorf("%s: %s", path, p)
		}
	}
}

func TestTcacheJobsCanReadPackages(t *testing.T) {
	problems, err := tcachePermissionProblems(readCI(t))
	if err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	for _, p := range problems {
		t.Errorf("ci.yml: %s", p)
	}
}

func TestRegistryStepProblemsCatchesAVariableRead(t *testing.T) {
	body := readFile(t, ciWorkflowPath)
	pull := "name: " + registryPullStep
	cases := map[string]string{
		"variable read": strings.Replace(body, "secrets.CI_IMAGE_REGISTRY ||", registryVarRead+" ||", 1),
		"hosted runner gets the secret": strings.Replace(body,
			"runner.environment != 'github-hosted' && secrets.CI_IMAGE_REGISTRY || ''", "secrets.CI_IMAGE_REGISTRY", 1),
		"pull step renamed": strings.Replace(body, pull, "name: Pull the toolchain image", 1),
		"GHCR_TOKEN line dropped": replaceAfter(body, pull, ghcrTokenLine,
			"GHCR_TOKEN: ${{ secrets.GITHUB_TOKEN }}"),
		"CI_IMAGE_REGISTRY line added back to a pull step": replaceAfter(body, pull, ghcrTokenLine,
			registrySecretLine+"\n          "+ghcrTokenLine),
		"push step name added back": strings.Replace(body, "      - "+pull,
			"      - name: "+registryPushStep+"\n        run: scripts/ci-image-cache.sh pull\n\n      - "+pull, 1),
	}
	for name, mutated := range cases {
		if mutated == body {
			t.Fatalf("%s: the mutation changed nothing; the fixture text has moved", name)
		}
		if len(registryStepProblems(mutated)) == 0 {
			t.Errorf("%s: registryStepProblems found nothing wrong", name)
		}
	}
}

func TestTcachePermissionProblemsCatchesAMissingPackagesRead(t *testing.T) {
	body := string(readCI(t))
	mutated := strings.ReplaceAll(body, "packages: read\n", "packages: none\n")
	if mutated == body {
		t.Fatal("the mutation changed nothing; the fixture text has moved")
	}
	problems, err := tcachePermissionProblems([]byte(mutated))
	if err != nil {
		t.Fatalf("parse mutated ci.yml: %v", err)
	}
	if len(problems) == 0 {
		t.Error("tcachePermissionProblems found nothing wrong with packages: none")
	}
}

// toolchainBuildProblems reports every ci.yml job whose "Build the toolchain
// image" step is not gated on the registry cache: the job has no `id: tcache`
// step before the build, or the build's `if:` does not skip it on a hit.
func toolchainBuildProblems(t *testing.T, body string) []string {
	t.Helper()
	const buildStep = "Build the toolchain image"
	const hitGuard = "steps.tcache.outputs.hit != 'true'"
	var problems []string
	order, jobs := ciJobs(t, body)
	for _, job := range order {
		pulled := false
		for _, step := range ciSteps(jobs[job]) {
			if stepName(step) != buildStep {
				if hasTrimmedLine(step, "id: tcache") {
					pulled = true
				}
				continue
			}
			if !pulled {
				problems = append(problems, fmt.Sprintf("job %s: %q has no `id: tcache` pull step before it", job, buildStep))
			}
			gated := false
			for _, line := range strings.Split(step, "\n") {
				trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
				if strings.HasPrefix(trimmed, "if:") && strings.Contains(trimmed, hitGuard) {
					gated = true
				}
			}
			if !gated {
				problems = append(problems, fmt.Sprintf("job %s: %q runs on a cache hit; its if: lacks %s", job, buildStep, hitGuard))
			}
		}
	}
	return problems
}

// TestToolchainBuildsOnlyOnACacheMiss requires every toolchain image build in
// ci.yml to follow the registry pull and to run only on a miss (#3003).
func TestToolchainBuildsOnlyOnACacheMiss(t *testing.T) {
	for _, p := range toolchainBuildProblems(t, string(readCI(t))) {
		t.Error(p)
	}
}

func TestToolchainBuildProblemsCatchesAnUngatedBuild(t *testing.T) {
	body := string(readCI(t))
	mutated := replaceAfter(body, "\n  coverage:\n", "&& steps.tcache.outputs.hit != 'true' ", "")
	if mutated == body {
		t.Fatal("the mutation changed nothing; the fixture text has moved")
	}
	for _, p := range toolchainBuildProblems(t, mutated) {
		if strings.HasPrefix(p, "job coverage:") {
			return
		}
	}
	t.Error("toolchainBuildProblems found nothing wrong with the coverage job's ungated build")
}
