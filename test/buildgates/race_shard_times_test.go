package buildgates

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	raceShardTimesPath = "test/race-shard-times.txt"
	modulePath         = "github.com/jeremyhahn/go-quicbaas"
)

// shardPackages runs `make -s shard-packages` with vars and returns its
// stdout lines, its combined stderr and whether it exited 0.
func shardPackages(t *testing.T, vars ...string) (pkgs []string, stderr string, ok bool) {
	t.Helper()
	return makeLines(t, "shard-packages", vars...)
}

// TestRaceShardTimesFileParses: every line of the measured-times file the
// race shards are dealt by (#3483) is a comment, blank, or `<seconds>
// <import path>` naming a package of this module once.
func TestRaceShardTimesFileParses(t *testing.T) {
	f, err := os.Open(filepath.Join(repoRoot, raceShardTimesPath))
	if err != nil {
		t.Fatalf("open %s: %v", raceShardTimesPath, err)
	}
	defer func() { _ = f.Close() }()
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Errorf("%s:%d: %q is not `<seconds> <import path>`", raceShardTimesPath, n, line)
			continue
		}
		if v, err := strconv.ParseFloat(fields[0], 64); err != nil || v < 0 {
			t.Errorf("%s:%d: %q is not a number of seconds", raceShardTimesPath, n, fields[0])
		}
		if !strings.HasPrefix(fields[1], modulePath+"/") {
			t.Errorf("%s:%d: %q is not a package of %s", raceShardTimesPath, n, fields[1], modulePath)
		}
		if seen[fields[1]] {
			t.Errorf("%s:%d: %s is listed twice", raceShardTimesPath, n, fields[1])
		}
		seen[fields[1]] = true
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read %s: %v", raceShardTimesPath, err)
	}
	if len(seen) == 0 {
		t.Fatalf("%s lists no package", raceShardTimesPath)
	}
}

// TestShardPackagesDealsByMeasuredTime: the package with the fewest test bytes,
// weighed by the times file at more than every other package together, takes
// a shard to itself, which the test-byte deal would never give it, and the
// shards stay disjoint and complete.
func TestShardPackagesDealsByMeasuredTime(t *testing.T) {
	all, stderr, ok := shardPackages(t, "SHARD=0", "SHARDS=1", "SHARD_PKGS=./scripts/...")
	if !ok || len(all) < 3 {
		t.Fatalf("shard-packages over ./scripts/... printed %q (ok %v): %s", all, ok, stderr)
	}
	// The lightest package by test bytes is the one the bytes deal would
	// never put alone; weigh it at an hour.
	heavy := all[len(all)-1]
	times := filepath.Join(t.TempDir(), "times.txt")
	fixture := "# fixture\n\n3600 " + heavy + "\n"
	for _, p := range all[:len(all)-1] {
		fixture += "1 " + p + "\n"
	}
	if err := os.WriteFile(times, []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	var union []string
	for i := range 2 {
		got, stderr, ok := shardPackages(t, "SHARD="+strconv.Itoa(i), "SHARDS=2", "SHARD_PKGS=./scripts/...", "RACE_SHARD_TIMES="+times)
		if !ok {
			t.Fatalf("shard %d of 2: %s", i, stderr)
		}
		if slices.Contains(got, heavy) && len(got) != 1 {
			t.Errorf("shard %d holds %s, weighed at 3600 s, with %d other packages; want it alone", i, heavy, len(got)-1)
		}
		union = append(union, got...)
	}
	slices.Sort(union)
	want := slices.Clone(all)
	slices.Sort(want)
	if !slices.Equal(union, want) {
		t.Errorf("the two shards hold %q; want every package once: %q", union, want)
	}
}

// TestShardPackagesRefusesBadTimes: a malformed or unreadable times file fails
// the deal, naming the file, rather than dealing by a guess.
func TestShardPackagesRefusesBadTimes(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(bad, []byte("fast "+modulePath+"/scripts/depscheck\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{"malformed": bad, "missing": filepath.Join(dir, "none.txt")} {
		t.Run(name, func(t *testing.T) {
			got, stderr, ok := shardPackages(t, "SHARD=0", "SHARDS=2", "SHARD_PKGS=./scripts/...", "RACE_SHARD_TIMES="+file)
			if ok {
				t.Fatalf("shard-packages with a %s times file exited 0 with %q", name, got)
			}
			out := stderr + strings.Join(got, "\n")
			if !strings.Contains(out, file) || slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, modulePath+"/") }) {
				t.Errorf("the refusal does not name %s alone, or a package was still dealt: %s", file, out)
			}
		})
	}
}

// TestRaceShardsCoverEveryPackageOnce: the four CI race shards, as
// coverage-shard-pkgs deals them by the committed times file, hold every
// COVER_PKGS package outside /proto under TEST_TAGS exactly once (#3483: no
// package leaves -race). The reference list is enumerated by go list here,
// not by the sharder, so a package the deal drops fails the test (#3553).
func TestRaceShardsCoverEveryPackageOnce(t *testing.T) {
	const shards = 4
	seen := map[string]int{}
	for i := range shards {
		// GO_TEST_PKGS= : the make running this test may narrow its own run.
		got, stderr, ok := makeLines(t, "coverage-shard-pkgs", "GO_TEST_PKGS=", "SHARD="+strconv.Itoa(i), "SHARDS="+strconv.Itoa(shards))
		if !ok || len(got) == 0 {
			t.Fatalf("coverage-shard-pkgs shard %d of %d: printed %d packages: %s", i, shards, len(got), stderr)
		}
		for _, p := range got {
			seen[p]++
		}
	}
	tags := makePrint(t, nil, "TEST_TAGS")
	patterns := strings.Fields(makePrint(t, nil, "COVER_PKGS"))
	whole := goListPackages(t, tags, patterns...)
	if len(whole) == 0 {
		t.Fatalf("go list -tags %q %v found no package outside /proto", tags, patterns)
	}
	for _, p := range whole {
		if seen[p] != 1 {
			t.Errorf("%s is in %d of the %d race shards; want exactly 1", p, seen[p], shards)
		}
		delete(seen, p)
	}
	for p := range seen {
		t.Errorf("%s is in a race shard but go list does not list it in COVER_PKGS", p)
	}
}

// TestShardPackagesWeighsUnmeasuredPackages: in a times file that measures
// every package but one, the unmeasured package is still dealt, weighed by
// its test bytes (#3553). The file weighs one package at an hour and the
// rest at nothing, so over three shards the hour takes a shard alone, the
// unmeasured package, weighing more than nothing, takes the second alone, and
// the measured-at-nothing packages share the third.
func TestShardPackagesWeighsUnmeasuredPackages(t *testing.T) {
	// Four fixture packages with _test.go files of controlled sizes: m1 and
	// m2 are measured at 40 s for 1000 bytes each (0.04 s per test byte), so
	// the unmeasured big (3000 bytes) weighs 120 s and small (100 bytes) 4 s.
	// Dealt over two shards that puts big alone and the rest together. A
	// fixed fallback, or the bytes at any rate but the measured one (0.01 s
	// per byte makes big 30 s), deals {m1 big} and {m2 small} instead.
	root := filepath.Join(repoRoot, "test", "buildgates", "testdata")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "shard")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.RemoveAll(dir)
		os.Remove(root) // only when empty: testdata the tree holds stays
	})
	rel, err := filepath.Rel(repoRoot, dir)
	if err != nil {
		t.Fatal(err)
	}
	importPath := func(name string) string { return modulePath + "/" + filepath.ToSlash(rel) + "/" + name }
	for name, size := range map[string]int{"m1": 1000, "m2": 1000, "big": 3000, "small": 100} {
		src := "package " + name + "\n"
		src += "//" + strings.Repeat("x", size-len(src)-3) + "\n"
		if len(src) != size {
			t.Fatalf("fixture %s is %d bytes, want %d", name, len(src), size)
		}
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, name+"_test.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	times := filepath.Join(t.TempDir(), "times.txt")
	fixture := "# fixture: big and small are not measured\n40 " + importPath("m1") + "\n40 " + importPath("m2") + "\n"
	if err := os.WriteFile(times, []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	pattern := "./" + filepath.ToSlash(rel) + "/..."
	want := [][]string{
		{importPath("big")},
		{importPath("m1"), importPath("m2"), importPath("small")},
	}
	var union []string
	for i := range 2 {
		got, stderr, ok := shardPackages(t, "SHARD="+strconv.Itoa(i), "SHARDS=2", "SHARD_PKGS="+pattern, "RACE_SHARD_TIMES="+times)
		if !ok {
			t.Fatalf("shard %d of 2: %s", i, stderr)
		}
		slices.Sort(got)
		if !slices.Equal(got, want[i]) {
			t.Errorf("shard %d of 2 holds %q; want %q (the unmeasured weighed by test bytes at the measured seconds per byte)", i, got, want[i])
		}
		union = append(union, got...)
	}
	slices.Sort(union)
	if all := goListPackages(t, makePrint(t, nil, "TEST_TAGS"), pattern); !slices.Equal(union, all) {
		t.Errorf("the two shards hold %q; want every package go list finds once: %q", union, all)
	}
}

// makeLines runs `make -s target vars...` and returns its non-blank stdout
// lines, its stderr and whether it exited 0.
func makeLines(t *testing.T, target string, vars ...string) (lines []string, stderr string, ok bool) {
	t.Helper()
	args := append([]string{"-s", "--no-print-directory", "-C", repoRoot, target}, vars...)
	cmd := exec.Command("make", args...)
	cmd.Env = cleanMakeEnv()
	var errb strings.Builder
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		if _, isExit := err.(*exec.ExitError); !isExit {
			t.Fatalf("make %s %v: %v", target, vars, err)
		}
	}
	for line := range strings.Lines(string(out)) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines, errb.String(), err == nil
}

// goListPackages lists the import paths of patterns under tags, as go list
// prints them, without those ending in /proto (the sharded targets' exclusion),
// sorted.
func goListPackages(t *testing.T, tags string, patterns ...string) []string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list", "-tags", tags}, patterns...)...)
	cmd.Dir = repoRoot
	// GOWORK=off as the Makefile exports it for the shard commands, so both
	// enumerations use the repository's own module graph.
	cmd.Env = cleanMakeEnv("GOWORK=off")
	var errb strings.Builder
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -tags %q %v: %v: %s", tags, patterns, err, errb.String())
	}
	var pkgs []string
	for line := range strings.Lines(string(out)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasSuffix(line, "/proto") {
			pkgs = append(pkgs, line)
		}
	}
	slices.Sort(pkgs)
	return pkgs
}

// TestGoListPackagesIgnoresWorkspace: the reference list the shard tests
// compare against uses the module graph the Makefile's shard commands use
// (GOWORK=off), not a go.work the environment names (#3582).
func TestGoListPackagesIgnoresWorkspace(t *testing.T) {
	t.Setenv("GOWORK", filepath.Join(t.TempDir(), "missing", "go.work"))
	got := goListPackages(t, "", "./scripts/...")
	if len(got) == 0 {
		t.Fatal("go list found no package under ./scripts/...")
	}
	want, stderr, ok := shardPackages(t, "SHARD=0", "SHARDS=1", "SHARD_PKGS=./scripts/...", "SHARD_TAGS=")
	if !ok {
		t.Fatalf("shard-packages under GOWORK=%s: %s", os.Getenv("GOWORK"), stderr)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("go list finds %q; the shard command %q", got, want)
	}
}
