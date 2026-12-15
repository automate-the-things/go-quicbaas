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
	all, stderr, ok := shardPackages(t, "SHARD=0", "SHARDS=1", "SHARD_PKGS=./scripts/...")
	if !ok || len(all) < 3 {
		t.Fatalf("shard-packages over ./scripts/... printed %q (ok %v): %s", all, ok, stderr)
	}
	// all is heaviest first: the first has test bytes, so a byte weight.
	unmeasured, heavy := all[0], all[len(all)-1]
	fixture := "# fixture: " + unmeasured + " is not measured\n3600 " + heavy + "\n"
	var rest []string
	for _, p := range all[1 : len(all)-1] {
		fixture += "0 " + p + "\n"
		rest = append(rest, p)
	}
	times := filepath.Join(t.TempDir(), "times.txt")
	if err := os.WriteFile(times, []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	var shards [][]string
	var union []string
	for i := range 3 {
		got, stderr, ok := shardPackages(t, "SHARD="+strconv.Itoa(i), "SHARDS=3", "SHARD_PKGS=./scripts/...", "RACE_SHARD_TIMES="+times)
		if !ok {
			t.Fatalf("shard %d of 3: %s", i, stderr)
		}
		slices.Sort(got)
		shards = append(shards, got)
		union = append(union, got...)
	}
	slices.Sort(rest)
	if !slices.ContainsFunc(shards, func(s []string) bool { return slices.Equal(s, []string{unmeasured}) }) {
		t.Errorf("no shard holds the unmeasured %s alone: %q", unmeasured, shards)
	}
	if !slices.ContainsFunc(shards, func(s []string) bool { return slices.Equal(s, []string{heavy}) }) {
		t.Errorf("no shard holds %s, weighed at 3600 s, alone: %q", heavy, shards)
	}
	if !slices.Equal(shards[2], rest) {
		t.Errorf("shard 2 of 3 holds %q; want the packages measured at 0 s: %q", shards[2], rest)
	}
	slices.Sort(union)
	if want := goListPackages(t, makePrint(t, nil, "TEST_TAGS"), "./scripts/..."); !slices.Equal(union, want) {
		t.Errorf("the three shards hold %q; want every package go list finds once: %q", union, want)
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
	cmd.Env = cleanMakeEnv()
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
