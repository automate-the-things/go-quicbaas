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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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

// fakeSerenaMCP answers an MCP initialize request only when started as a
// stdio MCP server for /workspace, the way serena start-mcp-server does.
const fakeSerenaMCP = `echo "serena $*" >> "$FAKE_LOG"
[ "$*" = "start-mcp-server --transport stdio --project /workspace" ] || { echo "usage: serena start-mcp-server" >&2; exit 2; }
read -r req
case "$req" in *'"method":"initialize"'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"Serena","version":"0"}}}'`

// agentSerenaRegistration returns the entrypoint's Serena registration: from
// SERENA_MCP_ARGS to the end of the if that sets SERENA_BLOCK.
func agentSerenaRegistration(t *testing.T, path string) string {
	t.Helper()
	body := readFile(t, path)
	start := strings.Index(body, "SERENA_MCP_ARGS=")
	if start < 0 {
		t.Fatalf("%s: no SERENA_MCP_ARGS", path)
	}
	end := strings.Index(body[start:], "\nfi\n")
	if end < 0 {
		t.Fatalf("%s: the Serena registration has no end", path)
	}
	return body[start : start+end+len("\nfi\n")]
}

// TestAgentEntrypointsRegisterSerenaMCP runs each entrypoint's Serena
// registration: it sends an MCP initialize request with the arguments it
// registers and registers Serena with exactly those arguments only when the
// server answers.
func TestAgentEntrypointsRegisterSerenaMCP(t *testing.T) {
	wantArgs := []string{"start-mcp-server", "--transport", "stdio", "--project", "/workspace"}
	for _, agent := range agentImageNames {
		t.Run(agent, func(t *testing.T) {
			path := filepath.Join(repoRoot, "deployments", "agents", agent, "entrypoint.sh")
			script := agentSerenaRegistration(t, path) + `printf 'BLOCK<<%s>>' "$SERENA_BLOCK"` + "\n"
			for _, c := range []struct {
				name, serena string
				register     bool
			}{
				{"answers", fakeSerenaMCP, true},
				{"does not answer", `echo "serena $*" >> "$FAKE_LOG"; cat > /dev/null`, false},
			} {
				t.Run(c.name, func(t *testing.T) {
					fakes := map[string]string{"serena": c.serena}
					log, out, err := agentRunStep(t, script, fakes, nil)
					if err != nil {
						t.Fatalf("registration failed: %v\n%s", err, out)
					}
					if want := "serena " + strings.Join(wantArgs, " "); len(log) != 1 || log[0] != want {
						t.Errorf("serena started as %q, want one start as %q", log, want)
					}
					_, rest, _ := strings.Cut(out, "BLOCK<<")
					block, ok := strings.CutSuffix(strings.TrimSpace(rest), ">>")
					if !ok {
						t.Fatalf("no SERENA_BLOCK printed\n%s", out)
					}
					block = strings.TrimSpace(block)
					if !c.register {
						if block != "" {
							t.Errorf("registered serena that did not answer: %q", block)
						}
						return
					}
					var cfg map[string]struct {
						Type    string   `json:"type"`
						Command string   `json:"command"`
						Args    []string `json:"args"`
					}
					if err := json.Unmarshal([]byte("{"+strings.TrimPrefix(block, ",")+"}"), &cfg); err != nil {
						t.Fatalf("serena block is not JSON: %v\n%s", err, block)
					}
					s := cfg["serena"]
					if s.Type != "stdio" || s.Command != "serena" || strings.Join(s.Args, " ") != strings.Join(wantArgs, " ") {
						t.Errorf("serena registered as %+v, want stdio serena %q", s, wantArgs)
					}
				})
			}
		})
	}
}
