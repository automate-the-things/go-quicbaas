package buildgates

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// chownInvocation returns the `docker run` that hands the cache mounts to the
// run's user, the invocation that precedes the sidecar's create.
func (r inImageRun) chownInvocation(t *testing.T) []string {
	t.Helper()
	for _, args := range r.invocations {
		if len(args) > 0 && args[0] == "run" && slices.Contains(args, "CHOWN") {
			return args
		}
	}
	t.Fatalf("no chown docker run among %q", r.invocations)
	return nil
}

// mountsOf returns every -v value in args.
func mountsOf(args []string) []string {
	var mounts []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-v" {
			mounts = append(mounts, args[i+1])
		}
	}
	return mounts
}

// TestInToolchainImageCacheDirBindsHostCaches: with CI_CACHE_DIR set (#3483),
// the stage's Go build and golangci-lint caches are that host directory's
// gobuild and golangci, created when missing and handed to the run's user
// recursively (an Actions cache restore leaves them the runner's), while the
// module cache stays the class's named volume.
func TestInToolchainImageCacheDirBindsHostCaches(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ci-cache")
	run := runInToolchainImage(t, map[string]string{"CI_CACHE_DIR": dir}, nil)
	create := run.containerArgs(t)
	mounts := mountsOf(create)
	for _, want := range []string{dir + "/gobuild:/cache/gobuild", dir + "/golangci:/cache/golangci"} {
		if !slices.Contains(mounts, want) {
			t.Errorf("docker create mounts %q; want %q among them", mounts, want)
		}
	}
	for _, m := range mounts {
		if strings.HasPrefix(m, "buildgates-ci-cache-pr-gobuild:") || strings.HasPrefix(m, "buildgates-ci-cache-pr-golangci:") {
			t.Errorf("docker create still mounts the named volume %q with CI_CACHE_DIR set", m)
		}
	}
	for _, sub := range []string{"gobuild", "golangci"} {
		if fi, err := os.Stat(filepath.Join(dir, sub)); err != nil || !fi.IsDir() {
			t.Errorf("CI_CACHE_DIR/%s was not created: %v", sub, err)
		}
	}
	chown := run.chownInvocation(t)
	chownMounts := mountsOf(chown)
	for _, want := range []string{dir + "/gobuild:/c/gobuild", dir + "/golangci:/c/golangci", "buildgates-ci-cache-pr-gomod:/c/gomod"} {
		if !slices.Contains(chownMounts, want) {
			t.Errorf("chown run mounts %q; want %q among them", chownMounts, want)
		}
	}
	script := chown[len(chown)-1]
	if !strings.Contains(script, "chown -R 10001:10001") || !strings.Contains(script, `[ -n "yes" ]`) {
		t.Errorf("chown script does not hand the host caches over recursively: %s", script)
	}
}

// TestInToolchainImageNoCacheDirKeepsVolumes: without CI_CACHE_DIR the caches
// are the class's named volumes, chowned at their top only, as before.
func TestInToolchainImageNoCacheDirKeepsVolumes(t *testing.T) {
	run := runInToolchainImage(t, nil, nil)
	mounts := mountsOf(run.containerArgs(t))
	for _, want := range []string{"buildgates-ci-cache-pr-gobuild:/cache/gobuild", "buildgates-ci-cache-pr-golangci:/cache/golangci"} {
		if !slices.Contains(mounts, want) {
			t.Errorf("docker create mounts %q; want %q among them", mounts, want)
		}
	}
	script := run.chownInvocation(t)
	if s := script[len(script)-1]; !strings.Contains(s, `[ -n "" ]`) {
		t.Errorf("chown script recurses with no CI_CACHE_DIR: %s", s)
	}
}

// TestInToolchainImageCacheDirRefusals: a relative CI_CACHE_DIR, or one with
// CI_CACHE=off, exits 2 before Docker is asked anything.
func TestInToolchainImageCacheDirRefusals(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"relative":  {"CI_CACHE_DIR": "ci-cache"},
		"cache off": {"CI_CACHE_DIR": "/tmp/ci-cache-off", "CI_CACHE": "off"},
	} {
		t.Run(name, func(t *testing.T) {
			run := runInToolchainImage(t, env, nil)
			if run.exitCode != 2 {
				t.Fatalf("exit %d, want 2 (stderr %q)", run.exitCode, run.stderr)
			}
			if !strings.Contains(run.stderr, "CI_CACHE_DIR") {
				t.Errorf("stderr %q does not name CI_CACHE_DIR", run.stderr)
			}
			for _, args := range run.invocations {
				if len(args) > 0 && (args[0] == "run" || args[0] == "create") {
					t.Errorf("docker %s ran after the refusal: %q", args[0], args)
				}
			}
		})
	}
}
