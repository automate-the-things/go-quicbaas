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
	// The whole list comes first: it fetches the modules the packages import,
	// which the shard commands (GOPROXY=off) then need in the module cache.
	tags := makePrint(t, nil, "TEST_TAGS")
	patterns := strings.Fields(makePrint(t, nil, "COVER_PKGS"))
	whole := goListPackages(t, tags, patterns...)
	if len(whole) == 0 {
		t.Fatalf("go list -tags %q %v found no package outside /proto", tags, patterns)
	}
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
// some packages, the unmeasured ones are still dealt, weighed by their test
// bytes at the measured packages' seconds per test byte (#3553). Each case
// passes only for rates in a narrow range around its own measured rate, and
// the cases' ranges are disjoint, so no fixed rate passes both (#3617).
func TestShardPackagesWeighsUnmeasuredPackages(t *testing.T) {
	// Each case builds fixture packages whose _test.go files have controlled
	// sizes, measures two of them, and checks the two-shard deal. Heaviest
	// first, each package goes to the lighter shard (ties to shard 0).
	cases := []struct {
		name  string
		sizes map[string]int     // test bytes of each fixture package
		times map[string]float64 // measured seconds; the rest are unmeasured
		want  [2][]string
	}{
		{
			// 80 s over 2000 measured bytes: 0.04 s per byte. u2 (1000 bytes)
			// weighs 40 s and u1 (500) 20 s: m2 55, u2 40, m1 25 and u1 20
			// deal {m2 u1} {m1 u2}. Only rates from 0.03 to 0.05 s per byte
			// (and the tie at 0.055) give this deal; 0.075 deals {m1 u2} {m2 u1}.
			name:  "rate 0.04",
			sizes: map[string]int{"m1": 1000, "m2": 1000, "u1": 500, "u2": 1000},
			times: map[string]float64{"m1": 25, "m2": 55},
			want:  [2][]string{{"m2", "u1"}, {"m1", "u2"}},
		},
		{
			// 150 s over 2000 measured bytes: 0.075 s per byte. u2 (1000 bytes)
			// weighs 75 s and u1 (500) 37.5 s: m2 110, u2 75, m1 40 and u1 37.5
			// deal {m2 u1} {m1 u2}. Only rates from 0.07 to 0.08 s per byte
			// (and the tie at 0.11) give this deal; 0.04 deals {m2} {m1 u1 u2}.
			name:  "rate 0.075",
			sizes: map[string]int{"m1": 1000, "m2": 1000, "u1": 500, "u2": 1000},
			times: map[string]float64{"m1": 40, "m2": 110},
			want:  [2][]string{{"m2", "u1"}, {"m1", "u2"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dealUnmeasuredFixture(t, tc.sizes, tc.times, tc.want)
		})
	}
}

// dealUnmeasuredFixture writes one fixture package per sizes entry, each with a
// _test.go file of exactly that many bytes, lists times as their measured
// seconds, and checks that shard-packages deals them over two shards as want
// (package names, each shard sorted) and that the shards hold every package once.
func dealUnmeasuredFixture(t *testing.T, sizes map[string]int, times map[string]float64, want [2][]string) {
	t.Helper()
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
	for name, size := range sizes {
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
	timesFile := filepath.Join(t.TempDir(), "times.txt")
	fixture := "# fixture: the packages not listed are not measured\n"
	for name, secs := range times {
		fixture += strconv.FormatFloat(secs, 'f', -1, 64) + " " + importPath(name) + "\n"
	}
	if err := os.WriteFile(timesFile, []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	pattern := "./" + filepath.ToSlash(rel) + "/..."
	var union []string
	for i := range 2 {
		got, stderr, ok := shardPackages(t, "SHARD="+strconv.Itoa(i), "SHARDS=2", "SHARD_PKGS="+pattern, "RACE_SHARD_TIMES="+timesFile)
		if !ok {
			t.Fatalf("shard %d of 2: %s", i, stderr)
		}
		slices.Sort(got)
		var wantPaths []string
		for _, name := range want[i] {
			wantPaths = append(wantPaths, importPath(name))
		}
		slices.Sort(wantPaths)
		if !slices.Equal(got, wantPaths) {
			t.Errorf("shard %d of 2 holds %q; want %q (the unmeasured weighed by test bytes at the measured seconds per byte)", i, got, wantPaths)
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
	// enumerations use the repository's own module graph. The caller's GOPROXY
	// (empty means go's own setting) replaces cleanMakeEnv's off, so a module
	// missing from the cache is fetched when the caller allows it.
	cmd.Env = cleanMakeEnv("GOWORK=off", "GOPROXY="+os.Getenv("GOPROXY"))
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
