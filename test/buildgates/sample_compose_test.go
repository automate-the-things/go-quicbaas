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
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// sampleComposeDir holds the Compose files of the sample configurations.
const sampleComposeDir = "configs/docker"

// sampleNode is one service of a sample Compose file that runs the released
// image.
type sampleNode struct {
	file    string // path below the repository root
	name    string
	command yaml.Node
	env     yaml.Node
	ports   []string
	mounts  []composeMount
	about   string // first comment of the file
	health  yaml.Node
}

// sampleNodes returns every service of the sample Compose files. Each one is
// built from the repository's Dockerfile.
func sampleNodes(t *testing.T) []sampleNode {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repoRoot, sampleComposeDir, "*.y*ml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no Compose file in %s (error %v)", sampleComposeDir, err)
	}
	var nodes []sampleNode
	for _, path := range paths {
		file := filepath.Join(sampleComposeDir, filepath.Base(path))
		var doc struct {
			Services map[string]struct {
				Build struct {
					Dockerfile string `yaml:"dockerfile"`
				} `yaml:"build"`
				Command     yaml.Node   `yaml:"command"`
				Environment yaml.Node   `yaml:"environment"`
				Ports       []string    `yaml:"ports"`
				Volumes     []yaml.Node `yaml:"volumes"`
				Healthcheck struct {
					Test yaml.Node `yaml:"test"`
				} `yaml:"healthcheck"`
			} `yaml:"services"`
		}
		content := readFile(t, path)
		about, _, _ := strings.Cut(content, "\nservices:")
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		if len(doc.Services) == 0 {
			t.Fatalf("%s has no service", file)
		}
		for _, name := range slices.Sorted(maps.Keys(doc.Services)) {
			svc := doc.Services[name]
			if svc.Build.Dockerfile != "Dockerfile" {
				t.Fatalf("%s: service %s is built from %q; this gate knows the entry point of Dockerfile only", file, name, svc.Build.Dockerfile)
			}
			node := sampleNode{file: file, name: name, command: svc.Command, env: svc.Environment, ports: svc.Ports, about: about, health: svc.Healthcheck.Test}
			for _, v := range svc.Volumes {
				m, err := parseComposeMount(v)
				if err != nil {
					t.Fatalf("%s: service %s: %v", file, name, err)
				}
				node.mounts = append(node.mounts, m)
			}
			nodes = append(nodes, node)
		}
	}
	return nodes
}

// composeArgs returns the arguments of a Compose command, in its list or its
// string form.
func composeArgs(command yaml.Node) []string {
	if command.Kind == yaml.ScalarNode {
		return strings.Fields(command.Value)
	}
	args := make([]string, 0, len(command.Content))
	for _, item := range command.Content {
		args = append(args, item.Value)
	}
	return args
}

// dockerfileExec returns the arguments of the last instruction of the given
// kind (ENTRYPOINT or CMD) of a Dockerfile, in its exec form.
func dockerfileExec(t *testing.T, dockerfile, instruction string) []string {
	t.Helper()
	var args []string
	for line := range strings.SplitSeq(dockerfile, "\n") {
		rest, ok := strings.CutPrefix(line, instruction+" ")
		if !ok {
			continue
		}
		args = nil
		if err := json.Unmarshal([]byte(rest), &args); err != nil {
			t.Fatalf("Dockerfile: %s is not in the exec form: %v", line, err)
		}
	}
	if len(args) == 0 {
		t.Fatalf("Dockerfile has no %s", instruction)
	}
	return args
}

// daemonStartCommands returns the commands cmd/quicbaasd/main.go adds to its
// root command: the ones that start a node.
func daemonStartCommands(t *testing.T) []string {
	t.Helper()
	path := filepath.Join(repoRoot, "cmd", "quicbaasd", "main.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	uses := map[string]string{} // variable of a cobra command -> its name
	var added []string          // variables passed to rootCmd.AddCommand
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			for i, value := range n.Values {
				ref, ok := value.(*ast.UnaryExpr)
				if !ok {
					continue
				}
				if lit, ok := ref.X.(*ast.CompositeLit); ok {
					if use := literalField(lit, "Use", nil); use != "" {
						uses[n.Names[i].Name] = strings.Fields(use)[0]
					}
				}
			}
		case *ast.CallExpr:
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "AddCommand" {
				return true
			}
			if on, ok := sel.X.(*ast.Ident); !ok || on.Name != "rootCmd" {
				return true
			}
			for _, arg := range n.Args {
				if id, ok := arg.(*ast.Ident); ok {
					added = append(added, id.Name)
				}
			}
		}
		return true
	})
	var commands []string
	for _, name := range added {
		if use := uses[name]; use != "" {
			commands = append(commands, use)
		}
	}
	if len(commands) == 0 {
		t.Fatalf("%s adds no command to rootCmd", path)
	}
	return commands
}

// startCommandProblem says why args, the arguments after the entry point of
// the image, start no node, or returns "".
func startCommandProblem(args, entrypoint, commands []string) string {
	switch {
	case len(args) == 0:
		return "names no command"
	case filepath.Base(args[0]) == filepath.Base(entrypoint[0]):
		return fmt.Sprintf("repeats the entry point %q", entrypoint[0])
	case !slices.Contains(commands, args[0]):
		return fmt.Sprintf("starts with %q, which is not one of the daemon's commands %q", args[0], commands)
	}
	return ""
}

// TestSampleComposeFilesNameADaemonCommand: the image's entry point is the
// daemon, so the command of a service is one of the daemon's commands and does
// not name the daemon again.
func TestSampleComposeFilesNameADaemonCommand(t *testing.T) {
	dockerfile := readRepoFile(t, "Dockerfile")
	entrypoint := dockerfileExec(t, dockerfile, "ENTRYPOINT")
	commands := daemonStartCommands(t)
	for _, node := range sampleNodes(t) {
		args := composeArgs(node.command)
		if len(args) == 0 {
			args = dockerfileExec(t, dockerfile, "CMD")
		}
		if problem := startCommandProblem(args, entrypoint, commands); problem != "" {
			t.Errorf("%s: service %s: the command %q %s", node.file, node.name, args, problem)
		}
	}
}

func TestStartCommandProblem(t *testing.T) {
	entrypoint := []string{"quicbaasd"}
	commands := []string{"start", "node"}
	for _, c := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"node", "--config", "/c.yaml"}, true},
		{[]string{"quicbaasd", "--config", "/c.yaml"}, false},
		{[]string{"/usr/local/bin/quicbaasd", "node"}, false},
		{[]string{"--config", "/c.yaml"}, false},
		{[]string{"serve"}, false},
		{nil, false},
	} {
		if got := startCommandProblem(c.args, entrypoint, commands); (got == "") != c.ok {
			t.Errorf("startCommandProblem(%q) = %q, want ok %v", c.args, got, c.ok)
		}
	}
}

// threeNodeCompose is the sample Compose file of a three-node Raft cluster.
const threeNodeCompose = sampleComposeDir + "/docker-compose.raft-3-node.yaml"

// TestSampleThreeNodeComposeFormsOneCluster: the three nodes start as members
// of one cluster only when they share the deployment and the member list, and
// each one has its own certificate and the identities of the others.
func TestSampleThreeNodeComposeFormsOneCluster(t *testing.T) {
	var nodes []sampleNode
	for _, node := range sampleNodes(t) {
		if node.file == threeNodeCompose {
			nodes = append(nodes, node)
		}
	}
	if len(nodes) != 3 {
		t.Fatalf("%s has %d nodes, want 3", threeNodeCompose, len(nodes))
	}
	const members = "1=node1:63000,2=node2:63000,3=node3:63000"
	for i, node := range nodes {
		if args := composeArgs(node.command); len(args) == 0 || args[0] != "node" {
			t.Errorf("%s: the command %q is not the daemon's multi-node command", node.name, args)
		}
		if id := composeEnvValue(node.env, "QUICBAAS_RAFT_DEPLOYMENT_ID"); id == "" || id == "0" || id != composeEnvValue(nodes[0].env, "QUICBAAS_RAFT_DEPLOYMENT_ID") {
			t.Errorf("%s: deployment id %q, want the same non-zero id on every node", node.name, id)
		}
		if got := composeEnvValue(node.env, "QUICBAAS_RAFT_JOIN_ADDRESSES"); got != members {
			t.Errorf("%s: join addresses %q, want %q", node.name, got, members)
		}
		identities := composeEnvValue(node.env, "QUICBAAS_RAFT_MEMBER_IDENTITIES")
		for peer := range nodes {
			entry := fmt.Sprintf("%d=spki:${QUICBAAS_NODE%d_SPKI:?", peer+1, peer+1)
			if want := peer != i; strings.Contains(identities, entry) != want {
				t.Errorf("%s: member identities %q; entry %q present: want %v", node.name, identities, entry, want)
			}
		}
		for key, file := range map[string]string{"CA": "ca.crt", "CERT": node.name + ".crt", "KEY": node.name + ".key"} {
			target := composeEnvValue(node.env, "QUICBAAS_RAFT_TLS_"+key+"_FILE")
			if !slices.ContainsFunc(node.mounts, func(m composeMount) bool {
				return m.Target == target && strings.HasSuffix(m.Source, "/"+file)
			}) {
				t.Errorf("%s: QUICBAAS_RAFT_TLS_%s_FILE is %q, which is not a mount of %s", node.name, key, target, file)
			}
		}
	}
}

// TestSampleComposeFilesRunOnSettingsTheContainerHas: a configuration file a
// node is told to read is mounted, the first comment names the command that
// runs, and the settings let the node serve.
func TestSampleComposeFilesRunOnSettingsTheContainerHas(t *testing.T) {
	imageArgs := dockerfileExec(t, readRepoFile(t, "Dockerfile"), "CMD")
	for _, node := range sampleNodes(t) {
		args := composeArgs(node.command)
		if len(args) == 0 {
			args = imageArgs
		}
		problems := nodeSettingProblems(node)
		if i := slices.Index(args, "--config"); i >= 0 && i+1 < len(args) {
			if !slices.ContainsFunc(node.mounts, func(m composeMount) bool { return m.Target == args[i+1] }) {
				problems = append(problems, fmt.Sprintf("reads %s, which nothing mounts", args[i+1]))
			}
		}
		if len(args) > 0 && !strings.Contains(node.about, "`quicbaasd "+args[0]+"`") {
			problems = append(problems, fmt.Sprintf("the first comment of the file does not say that it runs `quicbaasd %s`", args[0]))
		}
		for _, problem := range problems {
			t.Errorf("%s: service %s: %s", node.file, node.name, problem)
		}
	}
}

// nodeSettingProblems names what keeps a node from serving on the ports its
// file publishes. A network listener needs TLS, the first administrator needs
// a trust domain, and the image's user can write to /data only.
func nodeSettingProblems(node sampleNode) []string {
	var problems []string
	if composeEnvValue(node.env, "QUICBAAS_SECURITY_TLS_ENABLED") != "true" {
		problems = append(problems, "TLS is off, and the daemon refuses a network listener without it")
	}
	if composeEnvValue(node.env, "QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN") == "" {
		problems = append(problems, "no trust domain for the first administrator")
	}
	listeners := []string{
		composeEnvValue(node.env, "QUICBAAS_SERVER_REST_PORT"),
		composeEnvValue(node.env, "QUICBAAS_SERVER_GRPC_PORT"),
	}
	if _, port, ok := strings.Cut(composeEnvValue(node.env, "QUICBAAS_RAFT_LISTEN_ADDRESS"), ":"); ok {
		listeners = append(listeners, port)
	}
	for _, published := range node.ports {
		port := published[strings.LastIndex(published, ":")+1:]
		if port, _, _ = strings.Cut(port, "/"); !slices.Contains(listeners, port) {
			problems = append(problems, fmt.Sprintf("port %q reaches no listener of the node (%q)", published, listeners))
		}
	}
	for _, m := range node.mounts {
		if m.Type == "volume" && m.Target != "/data" {
			problems = append(problems, fmt.Sprintf("the volume at %s is not writable for the image's user; mount it at /data", m.Target))
		}
	}
	if !slices.ContainsFunc(composeArgs(node.health), func(arg string) bool { return strings.HasSuffix(arg, "/api/v1/health/live") }) {
		problems = append(problems, "the health check does not ask the liveness endpoint")
	}
	return problems
}
