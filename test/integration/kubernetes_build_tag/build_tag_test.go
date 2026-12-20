//go:build integration

// Package kubernetes_build_tag proves SPEC row kubernetes-build-tag on the
// shipped build: the binaries built with the repository's default tags link
// no k8s.io module and get the gate's stub, a program asking for the CRI
// endpoint gets a descriptive error without the tag and the component with
// it, and the unit model, key release, policy and image encryption packages
// never depend on the gate. Run it with `make
// integration-test-kubernetes-build-tag`, which passes the default tags in
// QUICBAAS_BUILD_TAGS.
package kubernetes_build_tag

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	modulePath = "github.com/jeremyhahn/go-quicbaas"
	gatePkg    = modulePath + "/pkg/kubernetes"
	probePkg   = "./test/integration/kubernetes_build_tag/testdata/probe"
)

// shippedBinaries are the commands built from this module.
var shippedBinaries = []string{"./cmd/quicbaasd", "./cmd/quicbaas", "./cmd/quicbaas-git-sign"}

// neverGated are the packages carrying the unit runtime, key release, policy
// and the image path; none of them may depend on the kubernetes gate in any
// build.
var neverGated = []string{"./pkg/fleet/unit/...", "./internal/containerruntime/...", "./internal/inprocessruntime/...", "./pkg/xkms/...", "./pkg/policy/...", "./pkg/ociregistry/..."}

// defaultTags returns the repository's default build tags. The make target
// passes them; running without them would test some other build, so it fails.
func defaultTags(t *testing.T) string {
	t.Helper()
	tags := strings.TrimSpace(os.Getenv("QUICBAAS_BUILD_TAGS"))
	if tags == "" {
		t.Fatal("QUICBAAS_BUILD_TAGS is empty: run make integration-test-kubernetes-build-tag")
	}
	for _, tag := range strings.Fields(tags) {
		if tag == "kubernetes" {
			t.Fatalf("QUICBAAS_BUILD_TAGS %q carries kubernetes: the default build must not", tags)
		}
	}
	return tags
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	return root
}

// goCmd runs go with args in the repository root and returns stdout, stderr
// and the run error.
func goCmd(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = repoRoot(t)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func goList(t *testing.T, args ...string) []string {
	t.Helper()
	out, errOut, err := goCmd(t, append([]string{"list"}, args...)...)
	if err != nil {
		t.Fatalf("go list %s: %v\n%s", strings.Join(args, " "), err, errOut)
	}
	return strings.Fields(out)
}

func TestKubernetesBuildTag_DefaultBuildLinksNoK8sModule(t *testing.T) {
	tags := defaultTags(t)
	deps := goList(t, append([]string{"-deps", "-tags", tags}, shippedBinaries...)...)
	if len(deps) < 100 {
		t.Fatalf("go list -deps of %v returned %d packages; the listing did not reach the binaries", shippedBinaries, len(deps))
	}
	for _, p := range deps {
		if strings.HasPrefix(p, "k8s.io/") {
			t.Errorf("default build (tags %q) links %s", tags, p)
		}
	}
}

func TestKubernetesBuildTag_StubSelectedByDefault(t *testing.T) {
	tags := defaultTags(t)
	off := goList(t, "-tags", tags, "-f", "{{join .GoFiles \" \"}}", gatePkg)
	on := goList(t, "-tags", tags+" kubernetes", "-f", "{{join .GoFiles \" \"}}", gatePkg)
	has := func(files []string, name string) bool {
		for _, f := range files {
			if f == name {
				return true
			}
		}
		return false
	}
	if !has(off, "gate_off.go") || has(off, "gate_on.go") {
		t.Errorf("default build compiles %v, want gate_off.go and not gate_on.go", off)
	}
	if !has(on, "gate_on.go") || has(on, "gate_off.go") {
		t.Errorf("kubernetes build compiles %v, want gate_on.go and not gate_off.go", on)
	}
}

// runProbe builds the probe with tags into a temporary directory and runs it,
// returning its stdout, stderr and run error (an *exec.ExitError carries its
// exit code, which `go run` would not pass through).
func runProbe(t *testing.T, tags string) (string, string, error) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "probe")
	if _, errOut, err := goCmd(t, "build", "-tags", tags, "-o", bin, probePkg); err != nil {
		t.Fatalf("go build -tags %q %s: %v\n%s", tags, probePkg, err, errOut)
	}
	cmd := exec.Command(bin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func TestKubernetesBuildTag_CRIEndpointWithoutTagIsDescriptiveError(t *testing.T) {
	tags := defaultTags(t)
	_, errOut, err := runProbe(t, tags)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("probe without the kubernetes tag: err=%v stderr=%q, want exit 3 (ErrNotBuilt)", err, errOut)
	}
	for _, want := range []string{"CRI endpoint", "not compiled into this build", "-tags kubernetes"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("probe error %q lacks %q", errOut, want)
		}
	}
}

func TestKubernetesBuildTag_CRIEndpointWithTagIsEnabled(t *testing.T) {
	tags := defaultTags(t)
	out, errOut, err := runProbe(t, tags+" kubernetes")
	if err != nil {
		t.Fatalf("probe with the kubernetes tag: %v\n%s", err, errOut)
	}
	if strings.TrimSpace(out) != "enabled" {
		t.Fatalf("probe with the kubernetes tag printed %q, want enabled", out)
	}
}

func TestKubernetesBuildTag_UnitKeyReleasePolicyImageNeverGated(t *testing.T) {
	tags := defaultTags(t)
	for _, set := range []string{tags, tags + " kubernetes"} {
		args := append([]string{"-deps", "-tags", set}, neverGated...)
		deps := goList(t, args...)
		// go list only warns when a pattern matches no package, so a moved or
		// renamed package would leave the check below nothing to inspect.
		if missing := missingRoots(deps, neverGated); len(missing) > 0 {
			t.Fatalf("with tags %q go list -deps %v did not list %v: the never-gated check would pass without inspecting them", set, neverGated, missing)
		}
		for _, p := range deps {
			if p == gatePkg {
				t.Errorf("with tags %q a never-gated package depends on %s", set, gatePkg)
			}
		}
	}
}

// missingRoots returns the root package of each pattern ("./pkg/x/..." is
// rooted at module/pkg/x) that the listing deps does not hold.
func missingRoots(deps, patterns []string) []string {
	listed := make(map[string]bool, len(deps))
	for _, p := range deps {
		listed[p] = true
	}
	var missing []string
	for _, pat := range patterns {
		root := modulePath + "/" + strings.TrimSuffix(strings.TrimPrefix(pat, "./"), "/...")
		if !listed[root] {
			missing = append(missing, root)
		}
	}
	return missing
}

// TestKubernetesBuildTag_MissingRootsRefusesUnlistedUnitModel proves the guard
// above: a listing without the unit model package is reported, and the full
// never-gated set is reported when the listing is empty.
func TestKubernetesBuildTag_MissingRootsRefusesUnlistedUnitModel(t *testing.T) {
	unit := modulePath + "/pkg/fleet/unit"
	var all []string
	for _, pat := range neverGated {
		all = append(all, modulePath+"/"+strings.TrimSuffix(strings.TrimPrefix(pat, "./"), "/..."))
	}
	if got := missingRoots(all, neverGated); len(got) != 0 {
		t.Fatalf("missingRoots of the full set = %v, want none", got)
	}
	var withoutUnit []string
	for _, p := range all {
		if p != unit {
			withoutUnit = append(withoutUnit, p)
		}
	}
	if got := missingRoots(withoutUnit, neverGated); len(got) != 1 || got[0] != unit {
		t.Fatalf("missingRoots without the unit model = %v, want [%s]", got, unit)
	}
	if got := missingRoots(nil, neverGated); len(got) != len(neverGated) {
		t.Fatalf("missingRoots of an empty listing = %v, want all %d roots", got, len(neverGated))
	}
}
