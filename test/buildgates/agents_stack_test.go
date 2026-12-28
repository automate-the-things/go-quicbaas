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

// The stack of `make integration-test-agents` runs only on a Docker host.
// These gates hold its start from the files that target really uses: the
// compose files its recipe names, merged in its order, the Dockerfile the
// node service builds and the recipe itself. The node initialises its barrier
// on an empty volume, its health check calls a program its image installs,
// and the suite and the agents reach it over https.

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const agentsTarget = "integration-test-agents"

// agentsComposeFile matches a compose file of the agents stack in a recipe.
var agentsComposeFile = regexp.MustCompile(`deployments/agents/[A-Za-z0-9_.-]+\.ya?ml`)

// agentsService is one service of the agents stack after compose's merge.
type agentsService struct {
	image       string
	dockerfile  string // repository path of the Dockerfile it builds, "" when it builds none
	command     []string
	env         map[string]string
	healthcheck []string
}

// agentsRecipe returns the recipe of the agents target.
func agentsRecipe(t *testing.T) string {
	t.Helper()
	recipe := makeRecipe(readRepoFile(t, "Makefile"), agentsTarget)
	if recipe == "" {
		t.Fatalf("Makefile has no %s target", agentsTarget)
	}
	return recipe
}

// agentsComposeFiles returns the compose files the recipe names, in its order.
func agentsComposeFiles(t *testing.T, recipe string) []string {
	t.Helper()
	var files []string
	for _, f := range agentsComposeFile.FindAllString(recipe, -1) {
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		t.Fatalf("the %s recipe names no compose file of deployments/agents", agentsTarget)
	}
	return files
}

// mapEntry returns the value of key in the mapping node m, or nil.
func mapEntry(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// sequenceValues returns the scalars of the sequence node n.
func sequenceValues(n *yaml.Node) []string {
	var out []string
	if n == nil || n.Kind != yaml.SequenceNode {
		return out
	}
	for _, v := range n.Content {
		out = append(out, v.Value)
	}
	return out
}

// mergeAgentsService merges service name over the compose files as compose
// does for the keys the gates read: a later file replaces image, build,
// command and the health check's test, `!reset` removes a key, and
// environment entries merge by name.
func mergeAgentsService(t *testing.T, files []string, name string) agentsService {
	t.Helper()
	svc := agentsService{env: map[string]string{}}
	found := false
	for _, file := range files {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(readRepoFile(t, file)), &doc); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		if len(doc.Content) == 0 {
			continue
		}
		def := mapEntry(mapEntry(doc.Content[0], "services"), name)
		if def == nil {
			continue
		}
		found = true
		dir := path.Dir(file)
		for i := 0; i+1 < len(def.Content); i += 2 {
			key, val := def.Content[i].Value, def.Content[i+1]
			reset := val.Tag == "!reset"
			switch key {
			case "image":
				svc.image = val.Value
				if reset {
					svc.image = ""
				}
			case "build":
				svc.dockerfile = ""
				if reset {
					continue
				}
				context, dockerfile := val.Value, "Dockerfile"
				if val.Kind == yaml.MappingNode {
					context = mapEntry(val, "context").Value
					if d := mapEntry(val, "dockerfile"); d != nil {
						dockerfile = d.Value
					}
				}
				svc.dockerfile = path.Join(dir, context, dockerfile)
			case "command":
				svc.command = sequenceValues(val)
				if reset {
					svc.command = nil
				}
			case "environment":
				if val.Kind == yaml.MappingNode {
					for j := 0; j+1 < len(val.Content); j += 2 {
						svc.env[val.Content[j].Value] = val.Content[j+1].Value
					}
					continue
				}
				for _, entry := range sequenceValues(val) {
					k, v, _ := strings.Cut(entry, "=")
					svc.env[k] = v
				}
			case "healthcheck":
				if test := mapEntry(val, "test"); test != nil {
					svc.healthcheck = sequenceValues(test)
				}
				if reset {
					svc.healthcheck = nil
				}
			}
		}
	}
	if !found {
		t.Fatalf("no compose file of %v defines the service %s", files, name)
	}
	return svc
}

// runtimeStage returns the last stage of a Dockerfile: the image that runs.
func runtimeStage(dockerfile string) string {
	if i := strings.LastIndex(dockerfile, "\nFROM "); i >= 0 {
		return dockerfile[i+1:]
	}
	return dockerfile
}

// stageInstalls reports whether the stage installs program: an `apk add`
// that names it, or a COPY to /usr/local/bin/program.
func stageInstalls(stage, program string) bool {
	joined := strings.ReplaceAll(stage, "\\\n", " ")
	for _, line := range strings.Split(joined, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "RUN":
			at := slices.Index(fields, "add")
			if at > 0 && fields[at-1] == "apk" && slices.Contains(fields[at+1:], program) {
				return true
			}
		case "COPY":
			if fields[len(fields)-1] == "/usr/local/bin/"+program {
				return true
			}
		}
	}
	return false
}

// recipeValue returns the value the recipe gives NAME=, without quotes, or "".
func recipeValue(recipe, name string) string {
	m := regexp.MustCompile(`(?m)(?:^|[\s;])` + name + `=("[^"]*"|\S+)`).FindStringSubmatch(recipe)
	if m == nil {
		return ""
	}
	return strings.Trim(m[1], `"`)
}

// TestAgentsNodeInitialisesItsBarrier: the node builds the integration node
// image, whose entrypoint is node-entrypoint.sh, and gets the passphrase it
// initialises an empty data volume with from the one the recipe sets before
// it starts the stack. A node that pulls an image no target builds, or starts
// quicbaasd with no init, boots sealed with no barrier the unseal can open.
func TestAgentsNodeInitialisesItsBarrier(t *testing.T) {
	recipe := agentsRecipe(t)
	svc := mergeAgentsService(t, agentsComposeFiles(t, recipe), "quicbaas")
	if svc.dockerfile == "" {
		t.Fatalf("the agents node runs the image %q, which the stack does not build, and no entrypoint initialises its barrier", svc.image)
	}
	dockerfile := readRepoFile(t, svc.dockerfile)
	if !strings.Contains(dockerfile, "COPY test/integration/node-entrypoint.sh /usr/local/bin/node-entrypoint.sh") {
		t.Errorf("%s does not install node-entrypoint.sh", svc.dockerfile)
	}
	if !strings.Contains(runtimeStage(dockerfile), `ENTRYPOINT ["/usr/local/bin/node-entrypoint.sh"]`) {
		t.Errorf("%s does not start through node-entrypoint.sh", svc.dockerfile)
	}
	// node-entrypoint.sh initialises only before `quicbaasd node` or `quicbaasd start`.
	if len(svc.command) < 2 || !strings.HasSuffix(svc.command[0], "quicbaasd") ||
		(svc.command[1] != "node" && svc.command[1] != "start") {
		t.Errorf("the agents node's command %q is not quicbaasd node or start, so node-entrypoint.sh initialises nothing", svc.command)
	}
	pass := svc.env["QUICBAAS_TEST_SEAL_PASSPHRASE"]
	if !strings.HasPrefix(pass, "${WAIT_STACK_SEAL_PASSPHRASE:?") {
		t.Errorf("the agents node takes QUICBAAS_TEST_SEAL_PASSPHRASE=%q, not the recipe's WAIT_STACK_SEAL_PASSPHRASE", pass)
	}
	set := strings.Index(recipe, "export WAIT_STACK_SEAL_PASSPHRASE")
	up := strings.Index(recipe, " up -d")
	if set < 0 || recipeValue(recipe, "WAIT_STACK_SEAL_PASSPHRASE") == "" {
		t.Errorf("the %s recipe does not set and export WAIT_STACK_SEAL_PASSPHRASE", agentsTarget)
	} else if up >= 0 && set > up {
		t.Errorf("the %s recipe starts the stack before it exports WAIT_STACK_SEAL_PASSPHRASE", agentsTarget)
	}
	if strings.Count(recipe, "WAIT_STACK_SEAL_PASSPHRASE=") != 1 {
		t.Errorf("the %s recipe sets WAIT_STACK_SEAL_PASSPHRASE more than once", agentsTarget)
	}
}

// TestAgentsNodeHealthCheckRunsInItsImage: the health check of the node, and
// the unseal the recipe runs in the container, call a program the image the
// node builds installs, over https verified against a CA.
func TestAgentsNodeHealthCheckRunsInItsImage(t *testing.T) {
	recipe := agentsRecipe(t)
	svc := mergeAgentsService(t, agentsComposeFiles(t, recipe), "quicbaas")
	if svc.dockerfile == "" {
		t.Fatalf("the agents node runs the image %q, which the stack does not build: nothing shows what its health check can call", svc.image)
	}
	if len(svc.healthcheck) < 2 {
		t.Fatalf("the agents node has no health check test: %q", svc.healthcheck)
	}
	var program string
	switch svc.healthcheck[0] {
	case "CMD":
		program = svc.healthcheck[1]
	case "CMD-SHELL":
		program = strings.Fields(svc.healthcheck[1])[0]
	default:
		t.Fatalf("the agents node's health check %q is neither CMD nor CMD-SHELL", svc.healthcheck)
	}
	stage := runtimeStage(readRepoFile(t, svc.dockerfile))
	if !stageInstalls(stage, path.Base(program)) {
		t.Errorf("the agents node's health check calls %s, which %s does not install", program, svc.dockerfile)
	}
	// wait_stack.sh unseal-services runs curl in the node's container.
	if strings.Contains(recipe, "wait_stack.sh unseal-services") && !stageInstalls(stage, "curl") {
		t.Errorf("the %s recipe unseals with curl in the node, which %s does not install", agentsTarget, svc.dockerfile)
	}
	check := strings.Join(svc.healthcheck, " ")
	if !strings.Contains(check, "https://") || !strings.Contains(check, "--cacert") {
		t.Errorf("the agents node's health check is not https verified against a CA: %s", check)
	}
	if slices.Contains(svc.healthcheck, "-k") || strings.Contains(check, "--insecure") || regexp.MustCompile(`\s-[a-zA-Z]*k`).MatchString(check) {
		t.Errorf("the agents node's health check switches certificate verification off: %s", check)
	}
}

// TestAgentsStackIsReachedOverHTTPS: the suite and the agents reach the node
// over https, and the suite verifies it against the fixture CA the node
// serves, which the recipe generates before it starts the stack.
func TestAgentsStackIsReachedOverHTTPS(t *testing.T) {
	recipe := agentsRecipe(t)
	for _, name := range []string{"QUICBAAS_URL", "QUICBAAS_NODE1_URL"} {
		if v := recipeValue(recipe, name); !strings.HasPrefix(v, "https://") {
			t.Errorf("the %s recipe gives the suite %s=%q, not an https address", agentsTarget, name, v)
		}
	}
	const ca = "$$PWD/test/integration/certs/ca.crt"
	for _, name := range []string{"QUICBAAS_INTEGRATION_CA_FILE", "QUICBAAS_TEST_PIV_CA"} {
		if v := recipeValue(recipe, name); v != ca {
			t.Errorf("the %s recipe gives the suite %s=%q, want the fixture CA %s", agentsTarget, name, v, ca)
		}
	}
	const certfixture = "$(GOCMD) run ./test/integration/certfixture/cmd test/integration/certs"
	certs, up := strings.Index(recipe, certfixture), strings.Index(recipe, " up -d")
	if certs < 0 || (up >= 0 && certs > up) {
		t.Errorf("the %s recipe does not generate the fixture certificates before it starts the stack", agentsTarget)
	}
	files := agentsComposeFiles(t, recipe)
	node := mergeAgentsService(t, files, "quicbaas")
	if !slices.ContainsFunc(node.command, func(arg string) bool { return strings.HasPrefix(arg, "/etc/quicbaas/") }) {
		t.Errorf("the agents node's command %q names no configuration file, so it serves no fixture certificate", node.command)
	}
	for _, agent := range []string{"claude-code-agent", "codex-agent", "opencode-agent"} {
		svc := mergeAgentsService(t, files, agent)
		if addr := svc.env["QUICBAAS_ADDRESS"]; !strings.HasPrefix(addr, "https://") {
			t.Errorf("%s reaches the node at %q, not over https", agent, addr)
		}
	}
}


// TestAgentsSuiteSignsInAsTheFixtureAdmin pins the files the suite signs in
// with. It runs on the host, where the helpers' default, the container path
// /etc/quicbaas/certs/admin.crt, does not exist: the recipe gives it the
// fixture administrator the node configuration names, as issued on the host.
func TestAgentsSuiteSignsInAsTheFixtureAdmin(t *testing.T) {
	recipe := agentsRecipe(t)
	for name, want := range map[string]string{
		"QUICBAAS_TEST_PIV_CERT": "$$PWD/test/integration/certs/admin.crt",
		"QUICBAAS_TEST_PIV_KEY":  "$$PWD/test/integration/certs/admin.key",
	} {
		if v := recipeValue(recipe, name); v != want {
			t.Errorf("the %s recipe gives the suite %s=%q, want the fixture admin's %s", agentsTarget, name, v, want)
		}
	}
}
