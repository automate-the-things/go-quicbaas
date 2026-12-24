//go:build integration

// Package plugin_host proves SPEC row plugin-host on built binaries. Its first
// part is the build gate: quicbaasd and quicbaas built with the repository's
// default tags link the gate package and no host code, and refuse a host
// turned on in configuration; built with quicbaas_plugin_host both link the
// host. Run it with `make integration-test-plugin-host`, which passes the
// default tags in QUICBAAS_BUILD_TAGS.
package plugin_host

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	gatePkg = "github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
	hostTag = "quicbaas_plugin_host"

	daemonCmd = "./cmd/quicbaasd"
	agentCmd  = "./cmd/quicbaas"
)

// defaultTags returns the repository's default build tags. The make target
// passes them; running without them would test some other build, so it fails.
func defaultTags(t *testing.T) string {
	t.Helper()
	tags := strings.TrimSpace(os.Getenv("QUICBAAS_BUILD_TAGS"))
	if tags == "" {
		t.Fatal("QUICBAAS_BUILD_TAGS is empty: run make integration-test-plugin-host")
	}
	if slices.Contains(strings.Fields(tags), hostTag) {
		t.Fatalf("QUICBAAS_BUILD_TAGS %q carries %s: the default build must not", tags, hostTag)
	}
	return tags
}

// goCmd runs go with args in the repository root and returns its stdout.
func goCmd(t *testing.T, args ...string) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	// The shipped binaries are built with cgo off.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String()
}

// hostPackages returns the packages of the host's own code cmd links when it
// is built with tags. It fails when the listing lacks the gate package: a
// binary that does not reach the gate would pass the check below unexamined.
func hostPackages(t *testing.T, cmd, tags string) []string {
	t.Helper()
	deps := strings.Fields(goCmd(t, "list", "-deps", "-tags", tags, cmd))
	if !slices.Contains(deps, gatePkg) {
		t.Fatalf("%s built with %q does not link %s", cmd, tags, gatePkg)
	}
	var host []string
	for _, p := range deps {
		if strings.HasPrefix(p, gatePkg+"/") {
			host = append(host, p)
		}
	}
	return host
}

func TestPluginHost_DefaultBuildLinksNoHostCode(t *testing.T) {
	tags := defaultTags(t)
	for _, cmd := range []string{daemonCmd, agentCmd} {
		if host := hostPackages(t, cmd, tags); len(host) > 0 {
			t.Errorf("%s built with the default tags links host code: %v", cmd, host)
		}
	}
}

func TestPluginHost_TaggedBuildLinksTheHostInBothBinaries(t *testing.T) {
	tags := defaultTags(t) + " " + hostTag
	for _, cmd := range []string{daemonCmd, agentCmd} {
		if host := hostPackages(t, cmd, tags); !slices.Contains(host, gatePkg+"/internal/host") {
			t.Errorf("%s built with %s links %v, want the host", cmd, hostTag, host)
		}
	}
}

// build compiles cmd with tags and returns the binary's path.
func build(t *testing.T, cmd, tags string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), filepath.Base(cmd))
	goCmd(t, "build", "-tags", tags, "-o", bin, cmd)
	return bin
}

// runToExit runs bin, which must exit with an error by itself, and returns
// what it printed.
func runToExit(t *testing.T, env []string, bin string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("%s kept running; it must refuse to start\n%s", bin, out)
	}
	if err == nil {
		t.Fatalf("%s exited 0; it must refuse to start\n%s", bin, out)
	}
	return string(out)
}

const refusal = "not compiled into this build"

func TestPluginHost_DefaultDaemonRefusesTheHostTurnedOn(t *testing.T) {
	bin := build(t, daemonCmd, defaultTags(t))
	out := runToExit(t, []string{"QUICBAAS_PLUGIN_HOST_ENABLED=true"}, bin, "start", "--data-dir", t.TempDir())
	for _, want := range []string{"plugin_host.enabled", refusal, "-tags " + hostTag} {
		if !strings.Contains(out, want) {
			t.Errorf("quicbaasd's refusal lacks %q:\n%s", want, out)
		}
	}
}

// agentArgs is a node agent command line that passes validation and then
// stops at a work directory it cannot create, so no run reaches enrollment.
func agentArgs(t *testing.T) []string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return []string{"fleet", "serve", "--plugin-host",
		"--server", "https://127.0.0.1:1", "--tenant", "t1",
		"--work-dir", filepath.Join(file, "work"),
		"--node-cert", "node.crt", "--node-key", "node.key", "--server-ca", "ca.crt",
		"--container-runtime", "none"}
}

func TestPluginHost_AgentTakesTheHostOnlyInATaggedBuild(t *testing.T) {
	tags := defaultTags(t)
	out := runToExit(t, nil, build(t, agentCmd, tags), agentArgs(t)...)
	if !strings.Contains(out, refusal) || !strings.Contains(out, "-tags "+hostTag) {
		t.Errorf("the default agent's refusal does not name the missing host:\n%s", out)
	}
	out = runToExit(t, nil, build(t, agentCmd, tags+" "+hostTag), agentArgs(t)...)
	if strings.Contains(out, refusal) || !strings.Contains(out, "not a directory") {
		t.Errorf("the tagged agent did not get past the host to its work directory:\n%s", out)
	}
}
