package buildgates

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// zipStub stands in for zip, which not every machine that runs the unit tests
// has. It writes the base name of each file it is given to the archive, as
// `zip -j` stores them, and fails on a missing file as zip does.
const zipStub = `#!/bin/sh
archive=
for arg in "$@"; do
	case "$arg" in
	-*) continue ;;
	esac
	if [ -z "$archive" ]; then
		archive=$arg
		continue
	fi
	[ -f "$arg" ] || exit 12
	basename "$arg" >>"$archive"
done
`

// TestReleaseTargetPacksEveryProgramItBuilds runs the recipe of make release
// over stand-ins for the binaries cross-compile builds. Each archive holds the
// daemon and the client of one platform, every built binary is in an archive,
// and checksums.txt has the digest of every archive.
func TestReleaseTargetPacksEveryProgramItBuilds(t *testing.T) {
	work := t.TempDir()
	bin, dist, stubs := filepath.Join(work, "bin"), filepath.Join(work, "dist"), filepath.Join(work, "stubs")
	for _, dir := range []string{bin, dist, stubs} {
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(stubs, "zip"), []byte(zipStub), 0o700); err != nil {
		t.Fatalf("write the zip stub: %v", err)
	}

	var built []string
	for _, m := range regexp.MustCompile(`-o bin/(\S+)`).FindAllStringSubmatch(repoMakeDryRun(t, "cross-compile"), -1) {
		built = append(built, m[1])
		if err := os.WriteFile(filepath.Join(bin, m[1]), []byte(m[1]), 0o600); err != nil {
			t.Fatalf("write the stand-in of %s: %v", m[1], err)
		}
	}
	if len(built) == 0 {
		t.Fatal("make -n cross-compile builds no binary into bin/")
	}

	// Archives of earlier runs: the one of this version is replaced, not added
	// to, and the one of its prerelease gets no line in checksums.txt.
	const prerelease = "quicbaas-1.2.3-alpha.1-linux-amd64.tar.gz"
	for _, name := range []string{"quicbaas-1.2.3-windows-amd64.zip", prerelease} {
		if err := os.WriteFile(filepath.Join(dist, name), []byte("stale\n"), 0o600); err != nil {
			t.Fatalf("write the stale %s: %v", name, err)
		}
	}

	cmd := exec.Command("make", "--no-print-directory", "-C", repoRoot,
		"-o", "cross-compile", "-o", "image-build", "-o", "trivy-image-release", "release",
		"BIN_DIR="+bin, "DIST_DIR="+dist, "VERSION=1.2.3")
	cmd.Env = cleanMakeEnv("PATH=" + stubs + string(os.PathListSeparator) + os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make release: %v\n%s", err, out)
	}

	entries, err := os.ReadDir(dist)
	if err != nil {
		t.Fatalf("read the release directory: %v", err)
	}
	var packed, sums []string
	for _, entry := range entries {
		if entry.Name() == "checksums.txt" || entry.Name() == prerelease {
			continue
		}
		archive := filepath.Join(dist, entry.Name())
		platform := regexp.MustCompile(`^quicbaas-1\.2\.3-(.+?)\.(?:tar\.gz|zip)$`).FindStringSubmatch(entry.Name())
		if platform == nil {
			t.Errorf("the release holds %s, which is no archive of a platform", entry.Name())
			continue
		}
		content := readFile(t, archive)
		digest := sha256.Sum256([]byte(content))
		sums = append(sums, hex.EncodeToString(digest[:])+"  "+entry.Name())

		if strings.HasSuffix(archive, ".tar.gz") {
			out, err := exec.Command("tar", "-tzf", archive).CombinedOutput()
			if err != nil {
				t.Fatalf("list %s: %v\n%s", entry.Name(), err, out)
			}
			content = string(out)
		}
		names := strings.Fields(content)
		packed = append(packed, names...)
		suffix := platform[1]
		if strings.HasPrefix(suffix, "windows-") {
			suffix += ".exe"
		}
		want := []string{"quicbaas-" + suffix, "quicbaasd-" + suffix}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Errorf("%s holds %q, want %q", entry.Name(), names, want)
		}
	}

	slices.Sort(built)
	slices.Sort(packed)
	if !slices.Equal(packed, built) {
		t.Errorf("the archives hold %q, want every binary cross-compile builds: %q", packed, built)
	}

	got := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(dist, "checksums.txt"))), "\n")
	slices.Sort(got)
	slices.Sort(sums)
	if !slices.Equal(got, sums) {
		t.Errorf("checksums.txt holds %q, want %q", got, sums)
	}
}
