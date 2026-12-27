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
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The agent Dockerfiles' install steps, run under sh with fakes for the tools
// they call: what each step asks for (the gopls dependency floors, Serena's
// dependency overrides, the opencode tarball for the build's architecture) is
// read from the fakes' log.

var agentArgDefault = regexp.MustCompile(`^ARG\s+([A-Z0-9_]+)=(.*)$`)

// agentArgDefaults reads the global ARG defaults of a Dockerfile (the ARGs
// before its first FROM), unquoting a quoted default as Docker does.
func agentArgDefaults(body string) map[string]string {
	out := map[string]string{}
	for _, raw := range joinContinuations(body) {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "FROM ") {
			break
		}
		if m := agentArgDefault.FindStringSubmatch(line); m != nil {
			out[m[1]] = strings.Trim(m[2], `"`)
		}
	}
	return out
}

// agentRunScript returns the shell of the one RUN whose text contains marker.
func agentRunScript(t *testing.T, path, marker string) string {
	t.Helper()
	var found []string
	for _, raw := range joinContinuations(readFile(t, path)) {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "RUN ") && strings.Contains(line, marker) {
			found = append(found, strings.TrimPrefix(line, "RUN "))
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s: %d RUN steps contain %q, want one", path, len(found), marker)
	}
	return found[0]
}

// agentRunStep runs script under sh with the fakes (name -> sh body) first on
// PATH, /tmp/ redirected into a scratch directory, and env set. Each fake can
// append to $FAKE_LOG. It returns the log and the step's error.
func agentRunStep(t *testing.T, script string, fakes, env map[string]string) ([]string, string, error) {
	t.Helper()
	dir := t.TempDir()
	bin, scratch := filepath.Join(dir, "bin"), filepath.Join(dir, "tmp")
	for _, d := range []string{bin, scratch} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range fakes {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	logPath := filepath.Join(dir, "log")
	cmd := exec.Command("sh", "-c", strings.ReplaceAll(script, "/tmp/", scratch+"/"))
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + dir, "FAKE_LOG=" + logPath, "SCRATCH=" + scratch}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	logBody, _ := os.ReadFile(logPath)
	var log []string
	for _, l := range strings.Split(strings.TrimSpace(string(logBody)), "\n") {
		if l != "" {
			log = append(log, l)
		}
	}
	return log, string(out), err
}

func agentToolchainPin(t *testing.T, name string) string {
	t.Helper()
	v := pinValues(t, filepath.Join(repoRoot, "pkg", "version", "toolchain.mk"), ":=")[name]
	if v == "" {
		t.Fatalf("toolchain.mk pins no %s", name)
	}
	return v
}

// TestAgentImageDependencyFloorDefaults holds each agent Dockerfile's
// dependency-floor defaults to toolchain.mk, so a build with no build
// arguments applies the floors the worker image applies.
func TestAgentImageDependencyFloorDefaults(t *testing.T) {
	want := map[string]string{
		"SERENA_DEPENDENCY_FLOORS":  agentToolchainPin(t, "SERENA_DEPENDENCY_FLOORS"),
		"GO_TOOL_DEPENDENCY_FLOORS": agentToolchainPin(t, "GO_TOOL_DEPENDENCY_FLOORS"),
	}
	for _, path := range agentImageDockerfiles {
		defaults := agentArgDefaults(readFile(t, path))
		names := []string{"SERENA_DEPENDENCY_FLOORS"}
		if strings.Contains(readFile(t, path), "AS gopls-builder") {
			names = append(names, "GO_TOOL_DEPENDENCY_FLOORS")
		}
		for _, name := range names {
			if got := defaults[name]; got != want[name] {
				t.Errorf("%s: ARG %s default %q, want the toolchain.mk floors %q", path, name, got, want[name])
			}
		}
	}
}

// fakeGoForGopls is a go that knows a module graph: `go list -m M` succeeds
// for the modules in FAKE_GRAPH, and x/tools resolves to FAKE_TOOLS.
const fakeGoForGopls = `echo "go $*" >> "$FAKE_LOG"
case "$1 $2" in
"list -m")
	if [ "$3" = -f ]; then echo "$FAKE_TOOLS"; exit 0; fi
	case " $FAKE_GRAPH " in *" $3 "*) exit 0 ;; esac
	exit 1 ;;
esac
if [ "$1" = build ]; then
	while [ $# -gt 0 ]; do if [ "$1" = -o ]; then : > "$SCRATCH/$(basename "$2")"; fi; shift; done
fi
exit 0`

// TestAgentImageGoplsBuiltWithFloors runs the claude-code and codex gopls
// build: it raises only the floors whose module is in gopls's graph, holds
// golang.org/x/tools at the version the gopls pin requires, and builds gopls
// from that module rather than with go install.
func TestAgentImageGoplsBuiltWithFloors(t *testing.T) {
	for _, agent := range []string{"claude-code", "codex"} {
		t.Run(agent, func(t *testing.T) {
			path := filepath.Join(repoRoot, "deployments", "agents", agent, "Dockerfile")
			body := readFile(t, path)
			if strings.Contains(body, "go install \"golang.org/x/tools/gopls") {
				t.Errorf("%s installs gopls with go install, which takes its dependencies as released", path)
			}
			defaults := agentArgDefaults(body)
			script := agentRunScript(t, path, "golang.org/x/tools/gopls@${GOPLS_VERSION}")
			log, out, err := agentRunStep(t, script, map[string]string{"go": fakeGoForGopls}, map[string]string{
				"GOPLS_VERSION":             defaults["GOPLS_VERSION"],
				"GO_TOOL_DEPENDENCY_FLOORS": defaults["GO_TOOL_DEPENDENCY_FLOORS"],
				"FAKE_GRAPH":                "golang.org/x/tools golang.org/x/mod golang.org/x/sync",
				"FAKE_TOOLS":                "v0.52.0",
			})
			if err != nil {
				t.Fatalf("gopls build failed: %v\n%s", err, out)
			}
			gets, replaces, builds := []string{}, []string{}, []string{}
			for _, l := range log {
				switch {
				case strings.HasPrefix(l, "go get "):
					gets = append(gets, l)
				case strings.HasPrefix(l, "go mod edit "):
					replaces = append(replaces, l)
				case strings.HasPrefix(l, "go build "):
					builds = append(builds, l)
				}
			}
			var inGraph []string
			for _, f := range strings.Fields(agentToolchainPin(t, "GO_TOOL_DEPENDENCY_FLOORS")) {
				if m, _, _ := strings.Cut(f, "@"); m == "golang.org/x/tools" || m == "golang.org/x/mod" {
					inGraph = append(inGraph, f)
				}
			}
			if len(inGraph) != 2 {
				t.Fatalf("toolchain.mk floors %q do not floor golang.org/x/tools and golang.org/x/mod", inGraph)
			}
			wantGets := []string{
				"go get golang.org/x/tools/gopls@" + agentToolchainPin(t, "GOPLS_VERSION"),
				"go get " + strings.Join(inGraph, " "),
			}
			if strings.Join(gets, "\n") != strings.Join(wantGets, "\n") {
				t.Errorf("go get calls %q, want %q (only floors in the graph)", gets, wantGets)
			}
			if len(replaces) != 1 || replaces[0] != "go mod edit -replace golang.org/x/tools=golang.org/x/tools@v0.52.0" {
				t.Errorf("replaces %q, want x/tools held at v0.52.0", replaces)
			}
			if len(builds) != 1 || !strings.HasSuffix(builds[0], " golang.org/x/tools/gopls") || !strings.Contains(builds[0], " -o ") {
				t.Errorf("builds %q, want one go build of golang.org/x/tools/gopls", builds)
			}
			if !strings.Contains(script, "-o /go/bin/gopls") || !strings.Contains(body, "COPY --from=gopls-builder /go/bin/gopls ") {
				t.Errorf("%s: the built gopls is not the one the image copies", path)
			}

			_, out, err = agentRunStep(t, script, map[string]string{"go": fakeGoForGopls}, map[string]string{
				"GOPLS_VERSION": defaults["GOPLS_VERSION"],
			})
			if err == nil {
				t.Errorf("gopls build without GO_TOOL_DEPENDENCY_FLOORS passed\n%s", out)
			}
		})
	}
}

// fakeUv records its arguments and the overrides file it is given.
const fakeUv = `echo "uv $*" >> "$FAKE_LOG"
while [ $# -gt 0 ]; do
	if [ "$1" = --overrides ]; then while read -r l; do echo "override $l" >> "$FAKE_LOG"; done < "$2"; fi
	shift
done`

// TestAgentImageSerenaAppliesFloors runs each agent image's Serena install:
// uv resolves the pinned Serena with every SERENA_DEPENDENCY_FLOORS
// requirement as an override of Serena's own pin.
func TestAgentImageSerenaAppliesFloors(t *testing.T) {
	for _, path := range agentImageDockerfiles {
		t.Run(filepath.Base(filepath.Dir(path)), func(t *testing.T) {
			defaults := agentArgDefaults(readFile(t, path))
			script := agentRunScript(t, path, "serena@${SERENA_VERSION}")
			fakes := map[string]string{
				"pip3":   `echo "pip3 $*" >> "$FAKE_LOG"`,
				"uv":     fakeUv,
				"serena": `exit 0`,
			}
			env := map[string]string{
				"SERENA_VERSION":           defaults["SERENA_VERSION"],
				"UV_VERSION":               defaults["UV_VERSION"],
				"SERENA_DEPENDENCY_FLOORS": defaults["SERENA_DEPENDENCY_FLOORS"],
			}
			log, out, err := agentRunStep(t, script, fakes, env)
			if err != nil {
				t.Fatalf("serena install failed: %v\n%s", err, out)
			}
			want := []string{
				"pip3 install --break-system-packages uv==" + agentToolchainPin(t, "UV_VERSION"),
				"uv pip install --system --break-system-packages --overrides " + "OVERRIDES" +
					" serena-agent @ git+https://github.com/oraios/serena@" + agentToolchainPin(t, "SERENA_VERSION"),
			}
			for _, f := range strings.Fields(agentToolchainPin(t, "SERENA_DEPENDENCY_FLOORS")) {
				want = append(want, "override "+f)
			}
			got := make([]string, len(log))
			for i, l := range log {
				got[i] = regexp.MustCompile(`--overrides \S+`).ReplaceAllString(l, "--overrides OVERRIDES")
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("serena install ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}

			delete(env, "SERENA_DEPENDENCY_FLOORS")
			if _, out, err := agentRunStep(t, script, fakes, env); err == nil {
				t.Errorf("serena install without SERENA_DEPENDENCY_FLOORS passed\n%s", out)
			}
		})
	}
}

// TestAgentImageOpencodeSelectsArchitecture runs the opencode install on each
// architecture: it downloads that architecture's release tarball and checks it
// against that architecture's pinned digest, and refuses any other.
func TestAgentImageOpencodeSelectsArchitecture(t *testing.T) {
	path := filepath.Join(repoRoot, "deployments", "agents", "opencode", "Dockerfile")
	defaults := agentArgDefaults(readFile(t, path))
	if got, want := defaults["OPENCODE_SHA256_AARCH64"], agentToolchainPin(t, "OPENCODE_SHA256_AARCH64"); got != want {
		t.Errorf("ARG OPENCODE_SHA256_AARCH64 default %q, want the pin %q", got, want)
	}
	script := agentRunScript(t, path, "sha256sum -c")
	version := agentToolchainPin(t, "OPENCODE_VERSION")
	env := map[string]string{
		"OPENCODE_VERSION":        defaults["OPENCODE_VERSION"],
		"OPENCODE_SHA256_X86_64":  defaults["OPENCODE_SHA256_X86_64"],
		"OPENCODE_SHA256_AARCH64": defaults["OPENCODE_SHA256_AARCH64"],
	}
	for _, c := range []struct{ arch, tarball, digest string }{
		{"x86_64", "opencode-linux-x64.tar.gz", "OPENCODE_SHA256_X86_64"},
		{"aarch64", "opencode-linux-arm64.tar.gz", "OPENCODE_SHA256_AARCH64"},
		{"riscv64", "", ""},
	} {
		t.Run(c.arch, func(t *testing.T) {
			fakes := map[string]string{
				"uname": "echo " + c.arch,
				"curl": `while [ $# -gt 0 ]; do case "$1" in -o) out="$2"; shift ;; https://*) url="$1" ;; esac; shift; done
echo "curl $url" >> "$FAKE_LOG"; : > "$out"`,
				"sha256sum": `while read -r sum file; do echo "sha256sum $sum $(basename "$file")" >> "$FAKE_LOG"; done`,
				"tar":       `exit 0`,
				"install":   `exit 0`,
				"opencode":  `echo "opencode ` + strings.TrimPrefix(version, "v") + `"`,
			}
			log, out, err := agentRunStep(t, script, fakes, env)
			if c.tarball == "" {
				if err == nil || len(log) != 0 {
					t.Errorf("install on %s passed or downloaded %q, want a refusal\n%s", c.arch, log, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("install on %s failed: %v\n%s", c.arch, err, out)
			}
			want := []string{
				"curl https://github.com/anomalyco/opencode/releases/download/" + version + "/" + c.tarball,
				"sha256sum " + agentToolchainPin(t, c.digest) + " " + c.tarball,
			}
			if strings.Join(log, "\n") != strings.Join(want, "\n") {
				t.Errorf("install on %s ran %q, want %q", c.arch, log, want)
			}
		})
	}
	for _, missing := range []string{"OPENCODE_SHA256_X86_64", "OPENCODE_SHA256_AARCH64"} {
		short := map[string]string{}
		for k, v := range env {
			if k != missing {
				short[k] = v
			}
		}
		if _, out, err := agentRunStep(t, script, map[string]string{"uname": "echo x86_64"}, short); err == nil {
			t.Errorf("install without %s passed\n%s", missing, out)
		}
	}
}

// agentRehome moves the absolute paths an agent's entrypoint and image
// validation write under root, so they run in a scratch directory.
func agentRehome(s, root string) string {
	s = strings.ReplaceAll(s, "/usr/local/bin/agent-configure.sh", root+"/configure.sh")
	for _, p := range []string{"/workspace/.mcp.json", "/workspace/.claude.json", "/home/agent/"} {
		s = strings.ReplaceAll(s, p, root+p)
	}
	return s
}

// agentScratch makes the directories an agent image has: /workspace and the
// agent user's home with each agent's config directory, under a new root.
func agentScratch(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"bin", "workspace", "home/agent/.claude", "home/agent/.codex", "home/agent/.config/opencode"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// agentEntrypointAt writes an agent's entrypoint, rehomed under root, to
// root/entrypoint.sh and returns its path.
func agentEntrypointAt(t *testing.T, agent, root string) string {
	t.Helper()
	path := filepath.Join(root, "entrypoint.sh")
	for name, dst := range map[string]string{"entrypoint.sh": path, "configure.sh": filepath.Join(root, "configure.sh")} {
		body := agentRehome(readFile(t, filepath.Join(repoRoot, "deployments", "agents", agent, name)), root)
		if err := os.WriteFile(dst, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// agentUtilities are the system utilities the entrypoints, configuration
// scripts and image validations run, besides the fakes a test gives.
var agentUtilities = []string{"sh", "cat", "sed", "grep", "head", "tail", "tr", "cut", "mktemp", "rm", "mkdir", "cp", "mv", "ls", "env", "timeout", "dirname", "basename", "chmod", "touch", "wc", "id", "printf", "test", "seq"}

// agentShellCmd prepares script to run under sh in root: PATH holds the fakes
// (name -> sh body) and then only agentUtilities, HOME is the agent user's
// home under root, and env is set. The fakes append to the log at the path it
// returns as well.
func agentShellCmd(t *testing.T, root string, fakes, env map[string]string, script string, args ...string) (*exec.Cmd, string) {
	t.Helper()
	bin, tools, logPath := filepath.Join(root, "bin"), filepath.Join(root, "tools"), filepath.Join(root, "calls.log")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range agentUtilities {
		if path, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(path, filepath.Join(tools, name)); err != nil && !os.IsExist(err) {
				t.Fatal(err)
			}
		}
	}
	for name, body := range fakes {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shell, append([]string{"-c", script, "sh"}, args...)...)
	cmd.Dir = filepath.Join(root, "workspace")
	cmd.Env = []string{"PATH=" + bin + ":" + tools, "HOME=" + filepath.Join(root, "home", "agent"), "FAKE_LOG=" + logPath}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return cmd, logPath
}

// agentLog reads the lines the fakes logged.
func agentLog(logPath string) []string {
	logBody, _ := os.ReadFile(logPath)
	var log []string
	for _, l := range strings.Split(strings.TrimSpace(string(logBody)), "\n") {
		if l != "" {
			log = append(log, l)
		}
	}
	return log
}

// agentRunShell runs script as agentShellCmd prepares it and returns the
// fakes' log, the combined output and the error.
func agentRunShell(t *testing.T, root string, fakes, env map[string]string, script string, args ...string) ([]string, string, error) {
	t.Helper()
	cmd, logPath := agentShellCmd(t, root, fakes, env, script, args...)
	out, err := cmd.CombinedOutput()
	return agentLog(logPath), string(out), err
}

// fakeAgentCLI logs the agent's argv as name<TAB>arg<TAB>arg..., in one
// write so that the fleet loop's fakes logging meanwhile do not split it.
func fakeAgentCLI(name string) string {
	return `line=` + name + `; tab=$(printf '\t'); for a in "$@"; do line="$line$tab$a"; done; printf '%s\n' "$line" >> "$FAKE_LOG"`
}

// agentSerenaArgs are the arguments Serena is registered with: a stdio MCP
// server for the workspace.
var agentSerenaArgs = []string{"start-mcp-server", "--transport", "stdio", "--project", "/workspace"}

// agentJSON reads a JSON file the entrypoint wrote.
func agentJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(readFile(t, path)), v); err != nil {
		t.Fatalf("%s is not JSON: %v\n%s", path, err, readFile(t, path))
	}
}

// TestAgentEntrypointsRegisterSerena runs each entrypoint with and without
// serena on PATH. It registers Serena in the configuration its agent reads,
// in that agent's format and with the stdio arguments, starts no Serena
// server itself, and registers in the fleet under the node ID the registry
// returns; codex also gets QuicBaaS as a native -c mcp_servers override.
func TestAgentEntrypointsRegisterSerena(t *testing.T) {
	type claudeServer struct {
		Type    string   `json:"type"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	for _, agent := range agentImageNames {
		cli := map[string]string{"claude-code": "claude", "codex": "codex", "opencode": "opencode"}[agent]
		for _, c := range []struct {
			name   string
			serena bool
			token  string
		}{
			{"serena", true, "test-token"},
			{"no serena", false, ""},
		} {
			t.Run(agent+"/"+c.name, func(t *testing.T) {
				root := agentScratch(t)
				fakes := map[string]string{
					cli:        fakeAgentCLI(cli),
					"curl":     fakeAgentRegistry,
					"hostname": `echo agent-host`,
					"sleep":    fakeAgentSleep,
				}
				if c.serena {
					fakes["serena"] = `echo "serena $*" >> "$FAKE_LOG"`
				}
				env := agentEnv(t, map[string]string{"OPENAI_API_KEY": "test-key"})
				if c.token != "" {
					env["QUICBAAS_MCP_TOKEN"] = c.token
				}
				log, out, err := agentRunShell(t, root, fakes, env, `exec sh "`+agentEntrypointAt(t, agent, root)+`" "$@"`, "--version")
				if err != nil {
					t.Fatalf("entrypoint failed: %v\n%s", err, out)
				}
				var argv [][]string
				var fleetCalls, initializes int
				for _, l := range log {
					switch {
					case strings.HasPrefix(l, "serena "):
						t.Errorf("the entrypoint started serena: %q", l)
					case strings.HasPrefix(l, "curl ") && strings.Contains(l, "-X POST https://127.0.0.1:9/api/v1/fleet?"):
						fleetCalls++
					case strings.HasPrefix(l, "curl ") && strings.Contains(l, "-X POST https://127.0.0.1:11443/mcp") && strings.Contains(l, `"method":"initialize"`):
						initializes++
						if auth := "Authorization: Bearer " + c.token; c.token != "" && !strings.Contains(l, auth) {
							t.Errorf("the initialize request has no %q: %q", auth, l)
						}
					case strings.HasPrefix(l, cli+"\t") || l == cli:
						argv = append(argv, strings.Split(l, "\t")[1:])
					}
				}
				if initializes != 1 {
					t.Errorf("MCP initialize requests %d, want 1\n%q", initializes, log)
				}
				if fleetCalls != 1 {
					t.Errorf("fleet registrations %d, want 1\n%q", fleetCalls, log)
				}
				if !strings.Contains(out, "Registered as node-1") {
					t.Errorf("the entrypoint did not take the node ID the registry returned:\n%s", out)
				}
				if len(argv) != 1 {
					t.Fatalf("%s ran %q, want once\n%s", cli, argv, out)
				}
				wantArgv := []string{"--version"}
				switch agent {
				case "claude-code":
					var cfg struct {
						MCPServers map[string]claudeServer `json:"mcpServers"`
					}
					agentJSON(t, filepath.Join(root, "workspace", ".mcp.json"), &cfg)
					var quicbaas struct {
						MCPServers map[string]struct {
							URL     string            `json:"url"`
							Headers map[string]string `json:"headers"`
						} `json:"mcpServers"`
					}
					agentJSON(t, filepath.Join(root, "workspace", ".mcp.json"), &quicbaas)
					q := quicbaas.MCPServers["quicbaas"]
					if q.URL != "https://127.0.0.1:11443/mcp" || (c.token != "") != (q.Headers["Authorization"] == "Bearer ${QUICBAAS_MCP_TOKEN}") {
						t.Errorf("claude quicbaas server %+v, want https on 11443 with the token's Authorization header %v", q, c.token != "")
					}
					s, ok := cfg.MCPServers["serena"]
					if ok != c.serena {
						t.Fatalf("serena registered %v, want %v: %+v", ok, c.serena, cfg.MCPServers)
					}
					if c.serena && (s.Type != "stdio" || s.Command != "serena" || strings.Join(s.Args, " ") != strings.Join(agentSerenaArgs, " ")) {
						t.Errorf("serena registered as %+v, want stdio serena %q", s, agentSerenaArgs)
					}
				case "codex":
					// QuicBaaS is a native streamable HTTP server on the MCP port of QUICBAAS_ADDRESS.
					if len(argv[0]) < 2 || argv[0][0] != "-c" || argv[0][1] != `mcp_servers.quicbaas.url="https://127.0.0.1:11443/mcp"` {
						t.Fatalf("codex argv %q, want the QuicBaaS server as the first -c mcp_servers override", argv[0])
					}
					argv[0] = argv[0][2:]
					if c.token != "" {
						// codex reads the bearer token from the environment variable.
						if len(argv[0]) < 2 || argv[0][0] != "-c" || argv[0][1] != `mcp_servers.quicbaas.bearer_token_env_var="QUICBAAS_MCP_TOKEN"` {
							t.Fatalf("codex argv %q, want the QuicBaaS bearer token override", argv[0])
						}
						argv[0] = argv[0][2:]
					}
					if c.serena {
						if len(argv[0]) != 5 || argv[0][0] != "-c" || argv[0][1] != `mcp_servers.serena.command="serena"` || argv[0][2] != "-c" {
							t.Fatalf("codex argv %q, want the Serena server as -c mcp_servers overrides", argv[0])
						}
						value, ok := strings.CutPrefix(argv[0][3], "mcp_servers.serena.args=")
						var args []string
						if !ok || json.Unmarshal([]byte(value), &args) != nil || strings.Join(args, " ") != strings.Join(agentSerenaArgs, " ") {
							t.Errorf("codex override %q, want mcp_servers.serena.args=%q", argv[0][3], agentSerenaArgs)
						}
						argv[0] = argv[0][4:]
					}
				case "opencode":
					var cfg struct {
						MCP map[string]json.RawMessage `json:"mcp"`
					}
					agentJSON(t, filepath.Join(root, "home", "agent", ".config", "opencode", "config.json"), &cfg)
					for name, raw := range cfg.MCP {
						var s struct {
							Type    string   `json:"type"`
							Command []string `json:"command"`
							URL     string   `json:"url"`
						}
						if err := json.Unmarshal(raw, &s); err != nil || (s.Type != "local" && s.Type != "remote") {
							t.Errorf("opencode mcp.%s is %s, want a local or remote server", name, raw)
						}
					}
					var q struct {
						URL     string            `json:"url"`
						Headers map[string]string `json:"headers"`
					}
					_ = json.Unmarshal(cfg.MCP["quicbaas"], &q)
					if q.URL != "https://127.0.0.1:11443/mcp" || (c.token != "") != (q.Headers["Authorization"] == "Bearer {env:QUICBAAS_MCP_TOKEN}") {
						t.Errorf("opencode mcp.quicbaas is %s, want https on 11443 with the token's Authorization header %v", cfg.MCP["quicbaas"], c.token != "")
					}
					raw, ok := cfg.MCP["serena"]
					if ok != c.serena {
						t.Fatalf("serena registered %v, want %v: %s", ok, c.serena, readFile(t, filepath.Join(root, "home", "agent", ".config", "opencode", "config.json")))
					}
					if c.serena {
						var s struct {
							Type    string   `json:"type"`
							Command []string `json:"command"`
							Enabled bool     `json:"enabled"`
						}
						_ = json.Unmarshal(raw, &s)
						want := append([]string{"serena"}, agentSerenaArgs...)
						if s.Type != "local" || !s.Enabled || strings.Join(s.Command, " ") != strings.Join(want, " ") {
							t.Errorf("opencode mcp.serena is %s, want an enabled local server running %q", raw, want)
						}
					}
				}
				if strings.Join(argv[0], " ") != strings.Join(wantArgv, " ") {
					t.Errorf("%s argv %q, want %q", cli, argv[0], wantArgv)
				}
			})
		}
	}
}

// fakeAgentRegistry is curl against a recording QuicBaaS: the MCP listener
// answers initialize (unless MCP_FAIL is set), the fleet registry fails the
// first REG_FAILS registrations and assigns node-N to the Nth, touching
// $FAKE_LOG.until on the UNTIL_REG-th, and answers 404 to heartbeats of the
// node HB_404 and 200 to the others.
const fakeAgentRegistry = `echo "curl $*" >> "$FAKE_LOG"
case "$*" in
*/heartbeat*)
	case "$*" in *"/fleet/${HB_404:-none}/heartbeat"*) printf 404 ;; *) printf 200 ;; esac ;;
*"-X DELETE"*) ;;
*"/api/v1/fleet?"*)
	n=$(( $(cat "$FAKE_LOG.reg" 2>/dev/null || echo 0) + 1 ))
	echo "$n" > "$FAKE_LOG.reg"
	[ "$n" -gt "${REG_FAILS:-0}" ] || exit 22
	echo "{\"node\":{\"id\":\"node-$n\"}}"
	[ "$n" != "${UNTIL_REG:-}" ] || touch "$FAKE_LOG.until" ;;
*/mcp*)
	[ -z "${MCP_FAIL:-}" ] || exit 7
	echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"QuicBaaS","version":"0"}}}' ;;
esac`

// fakeAgentSleep logs the delay asked for and sleeps briefly instead.
const fakeAgentSleep = `echo "sleep $*" >> "$FAKE_LOG"; exec "$REAL_SLEEP" 0.05`

// fakeLifecycleCLI is an agent CLI that, when UNTIL_REG is set, runs until
// the registry has made that registration, and exits with CLI_STATUS.
const fakeLifecycleCLI = `echo "cli $*" >> "$FAKE_LOG"
i=0
while [ -n "${UNTIL_REG:-}" ] && [ ! -e "$FAKE_LOG.until" ] && [ "$i" -lt 200 ]; do "$REAL_SLEEP" 0.05; i=$((i + 1)); done
exit "${CLI_STATUS:-0}"`

// agentEnv is the environment an entrypoint test runs with: QuicBaaS at an
// https address, REAL_SLEEP for the fakes, and extra.
func agentEnv(t *testing.T, extra map[string]string) map[string]string {
	t.Helper()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"QUICBAAS_ADDRESS": "https://127.0.0.1:9", "REAL_SLEEP": sleep, "OPENAI_API_KEY": "test-key"}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

// agentCLIName is the command each agent image runs.
var agentCLIName = map[string]string{"claude-code": "claude", "codex": "codex", "opencode": "opencode"}

// agentFleetCalls sorts the curl calls of a log into fleet registrations,
// heartbeats and deregistrations (each as the node it names), and sleeps.
func agentFleetCalls(log []string) (registrations int, heartbeats, deregistrations, sleeps []string) {
	for _, l := range log {
		switch {
		case strings.HasPrefix(l, "sleep "):
			sleeps = append(sleeps, strings.TrimPrefix(l, "sleep "))
		case !strings.HasPrefix(l, "curl "):
		case strings.Contains(l, "/heartbeat"):
			node, _, _ := strings.Cut(strings.SplitAfter(l, "/api/v1/fleet/")[1], "/")
			heartbeats = append(heartbeats, node)
		case strings.Contains(l, "-X DELETE"):
			node, _, _ := strings.Cut(strings.SplitAfter(l, "/api/v1/fleet/")[1], "?")
			deregistrations = append(deregistrations, node)
		case strings.Contains(l, "-X POST https://127.0.0.1:9/api/v1/fleet?"):
			registrations++
		}
	}
	return registrations, heartbeats, deregistrations, sleeps
}

// TestAgentEntrypointsSuperviseFleetNode runs each entrypoint against a
// recording registry. It checks the MCP listener before starting the agent and
// fails when the listener does not answer; it retries a failed registration
// with backoff and registers again when a heartbeat finds the registry no
// longer knows the node; and when the agent exits it deregisters the node it
// holds and exits with the agent's status.
func TestAgentEntrypointsSuperviseFleetNode(t *testing.T) {
	cases := []struct {
		name          string
		env           map[string]string
		wantStatus    int
		registrations int
		deregister    string
		sleeps        []string
		agentRuns     bool
	}{
		{"exit deregisters", map[string]string{"CLI_STATUS": "3"}, 3, 1, "node-1", nil, true},
		{"registration retried", map[string]string{"REG_FAILS": "2", "UNTIL_REG": "3"}, 0, 3, "node-3", []string{"1", "2"}, true},
		{"unknown node registers again", map[string]string{"HB_404": "node-1", "UNTIL_REG": "2"}, 0, 2, "node-2", []string{"30"}, true},
		{"MCP listener does not answer", map[string]string{"MCP_FAIL": "1", "QUICBAAS_MCP_CHECK_ATTEMPTS": "2"}, 1, 0, "", []string{"1"}, false},
	}
	for _, agent := range agentImageNames {
		for _, c := range cases {
			t.Run(agent+"/"+c.name, func(t *testing.T) {
				root := agentScratch(t)
				fakes := map[string]string{
					agentCLIName[agent]: fakeLifecycleCLI,
					"curl":              fakeAgentRegistry,
					"hostname":          `echo agent-host`,
					"sleep":             fakeAgentSleep,
				}
				log, out, err := agentRunShell(t, root, fakes, agentEnv(t, c.env), `exec sh "`+agentEntrypointAt(t, agent, root)+`"`)
				status := 0
				if ee, ok := err.(*exec.ExitError); ok {
					status = ee.ExitCode()
				} else if err != nil {
					t.Fatal(err)
				}
				if status != c.wantStatus {
					t.Errorf("entrypoint exited %d, want %d\n%s", status, c.wantStatus, out)
				}
				ran := false
				for _, l := range log {
					ran = ran || strings.HasPrefix(l, "cli ")
				}
				if ran != c.agentRuns {
					t.Errorf("agent ran %v, want %v\n%q", ran, c.agentRuns, log)
				}
				registrations, _, deregistrations, sleeps := agentFleetCalls(log)
				if registrations != c.registrations {
					t.Errorf("registrations %d, want %d\n%q", registrations, c.registrations, log)
				}
				var wantDereg []string
				if c.deregister != "" {
					wantDereg = []string{c.deregister}
				}
				if strings.Join(deregistrations, " ") != strings.Join(wantDereg, " ") {
					t.Errorf("deregistered %q, want %q\n%q", deregistrations, wantDereg, log)
				}
				if len(sleeps) < len(c.sleeps) || strings.Join(sleeps[:len(c.sleeps)], " ") != strings.Join(c.sleeps, " ") {
					t.Errorf("slept %q, want first %q", sleeps, c.sleeps)
				}
			})
		}
	}
}

// TestAgentEntrypointsRefuseBadConfiguration runs each entrypoint with a
// setting it must refuse. It exits 1 and names the setting, before it
// calls the MCP listener or the fleet registry and before it starts the agent.
func TestAgentEntrypointsRefuseBadConfiguration(t *testing.T) {
	cases := []struct {
		name string
		only string // the one agent the case applies to, or "" for all
		env  map[string]string
		want string
	}{
		{"no API key", "opencode", map[string]string{"OPENAI_API_KEY": ""}, "ERROR: OPENAI_API_KEY is required"},
		{"no address", "", map[string]string{"QUICBAAS_ADDRESS": ""}, "ERROR: QUICBAAS_ADDRESS is required"},
		{"MCP address without TLS", "", map[string]string{"QUICBAAS_MCP_ADDRESS": "http://127.0.0.1:11443/mcp"}, "http://127.0.0.1:11443/mcp is not an https:// URL"},
		{"missing CA bundle", "", map[string]string{"QUICBAAS_CA_CERT": "/nonexistent/ca.crt"}, "ERROR: QUICBAAS_CA_CERT /nonexistent/ca.crt is not readable"},
	}
	for _, agent := range agentImageNames {
		for _, c := range cases {
			if c.only != "" && c.only != agent {
				continue
			}
			t.Run(agent+"/"+c.name, func(t *testing.T) {
				root := agentScratch(t)
				fakes := map[string]string{
					agentCLIName[agent]: fakeLifecycleCLI,
					"curl":              fakeAgentRegistry,
					"hostname":          `echo agent-host`,
					"sleep":             fakeAgentSleep,
				}
				log, out, err := agentRunShell(t, root, fakes, agentEnv(t, c.env), `exec sh "`+agentEntrypointAt(t, agent, root)+`"`)
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 {
					t.Errorf("entrypoint returned %v, want exit status 1\n%s", err, out)
				}
				if !strings.Contains(out, c.want) {
					t.Errorf("the refusal does not say %q:\n%s", c.want, out)
				}
				for _, l := range log {
					if strings.HasPrefix(l, "curl ") || strings.HasPrefix(l, "cli ") {
						t.Errorf("the entrypoint went on after the refusal: %q", l)
					}
				}
			})
		}
	}
}

// TestAgentEntrypointsForwardTermination terminates each entrypoint while
// its agent runs: the agent gets the signal, and the entrypoint waits for it,
// deregisters the node and exits with the agent's status.
func TestAgentEntrypointsForwardTermination(t *testing.T) {
	for _, agent := range agentImageNames {
		t.Run(agent, func(t *testing.T) {
			root := agentScratch(t)
			ready := filepath.Join(root, "agent-ready")
			fakes := map[string]string{
				agentCLIName[agent]: `trap 'echo "cli TERM" >> "$FAKE_LOG"; exit 143' TERM
touch "` + ready + `"
while :; do "$REAL_SLEEP" 0.05; done`,
				"curl":     fakeAgentRegistry,
				"hostname": `echo agent-host`,
				"sleep":    fakeAgentSleep,
			}
			cmd, logPath := agentShellCmd(t, root, fakes, agentEnv(t, nil), `exec sh "`+agentEntrypointAt(t, agent, root)+`"`)
			var out strings.Builder
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					_ = cmd.Process.Kill()
					t.Fatalf("the agent did not start\n%s", out.String())
				}
				time.Sleep(20 * time.Millisecond)
			}
			// Give the entrypoint time to install its signal forwarding.
			time.Sleep(200 * time.Millisecond)
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			var err error
			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("the entrypoint did not exit after SIGTERM\n%s", out.String())
			}
			ee, ok := err.(*exec.ExitError)
			if !ok || ee.ExitCode() != 143 {
				t.Errorf("entrypoint ended with %v, want exit status 143\n%s", err, out.String())
			}
			log := agentLog(logPath)
			if !strings.Contains(strings.Join(log, "\n"), "cli TERM") {
				t.Errorf("the agent did not get SIGTERM\n%q", log)
			}
			if _, _, deregistrations, _ := agentFleetCalls(log); strings.Join(deregistrations, " ") != "node-1" {
				t.Errorf("deregistered %q, want node-1\n%q", deregistrations, log)
			}
		})
	}
}

// fakeValidationSerena answers an MCP initialize request when started as a
// stdio MCP server for a project directory that exists.
const fakeValidationSerena = `echo "serena $*" >> "$FAKE_LOG"
[ "$1 $2 $3 $4" = "start-mcp-server --transport stdio --project" ] && [ $# -eq 5 ] && [ -d "$5" ] || exit 2
read -r req
case "$req" in *'"method":"initialize"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"Serena","version":"0"}}}'`

// fakeValidationGopls finds a function of the module in its working
// directory, loading it through the go command as gopls does.
const fakeValidationGopls = `echo "gopls $*" >> "$FAKE_LOG"
command -v go >/dev/null 2>&1 || { echo "gopls: go command not found" >&2; exit 1; }
[ "$1" = workspace_symbol ] && grep -q '^module ' go.mod && grep -q "^func $2(" *.go || exit 1
echo "fixture.go:3:6-12 $2 Function"`

// fakeValidationCodex lists the MCP servers its -c overrides set, as codex
// mcp list --json does.
const fakeValidationCodex = `echo "codex $*" >> "$FAKE_LOG"
args=""
url=""
while [ $# -gt 0 ]; do
	case "$1" in -c) case "$2" in mcp_servers.serena.args=*) args="${2#mcp_servers.serena.args=}" ;; mcp_servers.quicbaas.url=*) url="${2#mcp_servers.quicbaas.url=}" ;; esac; shift ;; mcp) break ;; esac
	shift
done
[ "$1 $2 $3" = "mcp list --json" ] || exit 2
servers=""
if [ -n "$url" ]; then servers="{\"name\": \"quicbaas\", \"transport\": {\"type\": \"streamable_http\", \"url\": $url}}"; fi
if [ -n "$args" ]; then servers="${servers:+$servers, }{\"name\": \"serena\", \"transport\": {\"type\": \"stdio\", \"command\": \"serena\", \"args\": $args}}"; fi
printf '[%s]\n' "$servers"`

// TestAgentImagesValidateAtBuild runs each Dockerfile's image validation,
// as the agent user: Serena answers an MCP initialize request started with
// the entrypoint's arguments on a fixture module, gopls finds a symbol of that
// module through the image's go toolchain, and the agent CLI lists the Serena
// and QuicBaaS servers its configuration script registers. Each check fails
// the validation when it does not hold.
func TestAgentImagesValidateAtBuild(t *testing.T) {
	for _, agent := range agentImageNames {
		path := filepath.Join(repoRoot, "deployments", "agents", agent, "Dockerfile")
		body := readFile(t, path)
		script := agentRunScript(t, path, "image-validation")
		if u, v := strings.Index(body, "\nUSER agent\n"), strings.Index(body, "image-validation"); u < 0 || v < u {
			t.Errorf("%s: the image validation does not run as the agent user", path)
		}
		goImage := agent != "opencode"
		if goImage && (!strings.Contains(body, "COPY --from=gopls-builder /usr/local/go /usr/local/go") || !strings.Contains(body, `ENV PATH="/usr/local/go/bin:${PATH}"`)) {
			t.Errorf("%s: the runtime image does not carry the Go toolchain on PATH", path)
		}
		fakes := func() map[string]string {
			f := map[string]string{
				"serena":   fakeValidationSerena,
				"curl":     `echo "curl $*" >> "$FAKE_LOG"`,
				"hostname": `echo agent-host`,
				"codex":    fakeValidationCodex,
				"opencode": `echo "opencode $*" >> "$FAKE_LOG"; [ "$1 $2" = "debug config" ] && cat "$HOME/.config/opencode/config.json"`,
			}
			if goImage {
				f["gopls"], f["go"] = fakeValidationGopls, `exit 0`
			}
			return f
		}
		cases := []struct {
			name   string
			change func(map[string]string)
			pass   bool
		}{
			{"validates", func(map[string]string) {}, true},
			{"serena does not answer", func(f map[string]string) { f["serena"] = `cat > /dev/null; exit 0` }, false},
		}
		if goImage {
			cases = append(cases, struct {
				name   string
				change func(map[string]string)
				pass   bool
			}{"no go toolchain", func(f map[string]string) { delete(f, "go") }, false})
		}
		switch agent {
		case "codex":
			cases = append(cases, struct {
				name   string
				change func(map[string]string)
				pass   bool
			}{"codex lists no serena", func(f map[string]string) { f["codex"] = `echo '[]'` }, false},
				struct {
					name   string
					change func(map[string]string)
					pass   bool
				}{"codex lists no quicbaas", func(f map[string]string) {
					f["codex"] = `echo '[{"name": "serena", "transport": {"type": "stdio", "command": "serena", "args": ["start-mcp-server"]}}]'`
				}, false})
		case "opencode":
			cases = append(cases, struct {
				name   string
				change func(map[string]string)
				pass   bool
			}{"opencode config has no serena", func(f map[string]string) { f["opencode"] = `echo '{"mcp": {}}'` }, false})
		}
		for _, c := range cases {
			t.Run(agent+"/"+c.name, func(t *testing.T) {
				root := agentScratch(t)
				entry := agentEntrypointAt(t, agent, root)
				run := strings.ReplaceAll(agentRehome(script, root), "/usr/local/bin/entrypoint.sh", entry)
				f := fakes()
				c.change(f)
				log, out, err := agentRunShell(t, root, f, nil, run)
				if c.pass != (err == nil) {
					t.Fatalf("validation passed %v, want %v: %v\n%s\n%q", err == nil, c.pass, err, out, log)
				}
				if !c.pass {
					return
				}
				var serenaStarts []string
				for _, l := range log {
					if strings.HasPrefix(l, "serena ") {
						serenaStarts = append(serenaStarts, l)
					}
				}
				want := "serena " + strings.Join(agentSerenaArgs[:len(agentSerenaArgs)-1], " ") + " "
				if len(serenaStarts) != 1 || !strings.HasPrefix(serenaStarts[0], want) {
					t.Errorf("validation started serena as %q, want once as %q<fixture>", serenaStarts, want)
				}
				if goImage && !strings.Contains(strings.Join(log, "\n"), "gopls workspace_symbol Answer") {
					t.Errorf("validation did not look up a symbol with gopls: %q", log)
				}
				for _, leftover := range []string{"workspace/.mcp.json", "home/agent/.codex/config.json", "home/agent/.config/opencode/config.json"} {
					if _, err := os.Stat(filepath.Join(root, leftover)); err == nil {
						t.Errorf("validation left %s in the image", leftover)
					}
				}
			})
		}
	}
}
