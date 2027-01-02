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

package softwarefactoryworker

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/version"
)

// variantDockerfiles is every worker image variant this package builds.
var variantDockerfiles = []string{
	"go-trusted-platform.Dockerfile",
	"go-xkms.Dockerfile",
	"trusted-firmware.Dockerfile",
	"xkey-android.Dockerfile",
}

// variantFixedPackageFloors is every package the variant vulnerability scan
// flagged with a Debian security fix, at its fixed version. Each variant
// Dockerfile's floor list must carry all of them.
var variantFixedPackageFloors = []string{
	"libkrb5-3=1.21.3-5+deb13u2",
	"libgssapi-krb5-2=1.21.3-5+deb13u2",
	"libk5crypto3=1.21.3-5+deb13u2",
	"libkrb5support0=1.21.3-5+deb13u2",
	"libgssrpc4t64=1.21.3-5+deb13u2",
	"libkadm5clnt-mit12=1.21.3-5+deb13u2",
	"libkadm5srv-mit12=1.21.3-5+deb13u2",
	"libkdb5-10t64=1.21.3-5+deb13u2",
	"libkrb5-dev=1.21.3-5+deb13u2",
	"krb5-multidev=1.21.3-5+deb13u2",
	"linux-libc-dev=6.12.118-1",
	"libwebkit2gtk-4.1-0=2.54.3-1~deb13u1",
	"libjavascriptcoregtk-4.1-0=2.54.3-1~deb13u1",
	"libwebkit2gtk-4.1-dev=2.54.3-1~deb13u1",
	"libjavascriptcoregtk-4.1-dev=2.54.3-1~deb13u1",
	"gir1.2-webkit2-4.1=2.54.3-1~deb13u1",
	"gir1.2-javascriptcoregtk-4.1=2.54.3-1~deb13u1",
}

func readVariantDockerfile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("variants", name))
	if err != nil {
		t.Fatalf("read variant %s: %v", name, err)
	}
	return string(data)
}

// TestVariantDockerfiles_UpgradeAndCheckFixedPackages proves each variant
// upgrades the base image's packages in its own apt RUN, and fails its build
// when a package the scan flagged is still below its fixed version.
func TestVariantDockerfiles_UpgradeAndCheckFixedPackages(t *testing.T) {
	for _, name := range variantDockerfiles {
		t.Run(name, func(t *testing.T) {
			dockerfile := readVariantDockerfile(t, name)
			updateAt := strings.Index(dockerfile, " update \\")
			upgradeAt := strings.Index(dockerfile, " upgrade -y \\")
			installAt := strings.Index(dockerfile, " install -y ")
			if updateAt == -1 || upgradeAt == -1 || installAt == -1 || !(updateAt < upgradeAt && upgradeAt < installAt) {
				t.Errorf("want apt-get update, then upgrade -y, then install -y; got offsets %d, %d, %d", updateAt, upgradeAt, installAt)
			}
			for _, floor := range variantFixedPackageFloors {
				if !strings.Contains(dockerfile, floor) {
					t.Errorf("the floor list does not carry %s", floor)
				}
			}
			checkAt := strings.Index(dockerfile, `dpkg --compare-versions "$v" ge "$min"`)
			cleanAt := strings.Index(dockerfile, "rm -rf /var/lib/apt/lists/*")
			if checkAt == -1 || cleanAt == -1 || checkAt > cleanAt {
				t.Errorf("want the dpkg --compare-versions floor check before the apt lists are removed; got offsets %d, %d", checkAt, cleanAt)
			}
		})
	}
}

// variantFloorCheckScript cuts the `for floor in ... done` loop out of a
// variant Dockerfile and joins its backslash-newline continuations, as Docker
// does before it hands RUN text to /bin/sh -c.
func variantFloorCheckScript(t *testing.T, dockerfile string) string {
	t.Helper()
	start := strings.Index(dockerfile, "for floor in")
	if start == -1 {
		t.Fatalf("the Dockerfile has no `for floor in` loop")
	}
	end := strings.Index(dockerfile[start:], "done")
	if end == -1 {
		t.Fatalf("the `for floor in` loop has no `done`")
	}
	script := strings.ReplaceAll(dockerfile[start:start+end+len("done")], "\\\n", " ")
	if !strings.Contains(script, "exit 1") {
		t.Fatalf("the floor check loop does not exit 1 on a below-floor package:\n%s", script)
	}
	return script
}

// runVariantFloorCheck runs a floor check script with a stub dpkg-query that
// reports installed's versions (and knows no other package); the real dpkg
// compares the versions.
func runVariantFloorCheck(t *testing.T, script string, installed map[string]string) (string, error) {
	t.Helper()
	bin := t.TempDir()
	pkgs := t.TempDir()
	for pkg, v := range installed {
		if err := os.WriteFile(filepath.Join(pkgs, pkg), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stub := "#!/bin/sh\nfor last; do :; done\n[ -f \"$FAKE_PKG_DIR/$last\" ] || exit 1\ncat \"$FAKE_PKG_DIR/$last\"\n"
	if err := os.WriteFile(filepath.Join(bin, "dpkg-query"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_PKG_DIR="+pkgs)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stderr.String(), err
}

// TestVariantDockerfiles_FloorCheckRejectsBelowFloor runs each variant's
// floor check against controlled package versions, so a build with a package
// below its fixed version fails and one at or above every floor passes.
func TestVariantDockerfiles_FloorCheckRejectsBelowFloor(t *testing.T) {
	if _, err := exec.LookPath("dpkg"); err != nil {
		t.Fatalf("dpkg is required to run the variant floor check: %v", err)
	}
	type floor struct{ pkg, min string }
	var floors []floor
	for _, entry := range variantFixedPackageFloors {
		pkg, min, _ := strings.Cut(entry, "=")
		floors = append(floors, floor{pkg, min})
	}
	at := func(suffix func(f floor) string) map[string]string {
		installed := map[string]string{}
		for _, f := range floors {
			installed[f.pkg] = f.min + suffix(f)
		}
		return installed
	}
	for _, name := range variantDockerfiles {
		t.Run(name, func(t *testing.T) {
			script := variantFloorCheckScript(t, readVariantDockerfile(t, name))
			for _, pass := range []struct {
				name      string
				installed map[string]string
			}{
				{"equal", at(func(floor) string { return "" })},
				{"newer", at(func(floor) string { return "+1" })},
				{"not installed", map[string]string{}},
			} {
				t.Run(pass.name, func(t *testing.T) {
					if stderr, err := runVariantFloorCheck(t, script, pass.installed); err != nil {
						t.Errorf("floor check failed: %v\n%s", err, stderr)
					}
				})
			}
			for _, below := range floors {
				t.Run("below/"+below.pkg, func(t *testing.T) {
					installed := at(func(f floor) string {
						if f.pkg == below.pkg {
							return "~"
						}
						return ""
					})
					stderr, err := runVariantFloorCheck(t, script, installed)
					if err == nil {
						t.Fatalf("floor check passed with %s at %s~", below.pkg, below.min)
					}
					want := below.pkg + " " + below.min + "~ is below its fixed version " + below.min
					if !strings.Contains(stderr, want) {
						t.Errorf("stderr = %q, want it to contain %q", stderr, want)
					}
				})
			}
		})
	}
}

// TestVariantDockerfiles_ListIsTheDirectory proves the list the variant tests
// range over names every variants/*.Dockerfile, so none escapes them.
func TestVariantDockerfiles_ListIsTheDirectory(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("variants", "*.Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, path := range paths {
		names = append(names, filepath.Base(path))
	}
	slices.Sort(names)
	if want := slices.Sorted(slices.Values(variantDockerfiles)); !slices.Equal(names, want) {
		t.Errorf("variants/ holds %q, but variantDockerfiles lists %q", names, want)
	}
}

// variantToolsLayerPackages is every package of the tools layer the
// go-trusted-platform and trusted-firmware variants share.
var variantToolsLayerPackages = strings.Fields(`
	file cpio zstd lz4 lzop libarchive-tools 7zip zip xxd xorriso syslinux-utils
	qemu-utils parted fdisk gdisk dosfstools e2fsprogs mtools squashfs-tools
	swtpm swtpm-tools tpm2-tools device-tree-compiler sbsigntool wget fakeroot
	busybox kmod bison flex bc cmake ninja-build gnupg uuid-runtime iproute2
	netcat-openbsd bind9-dnsutils chrpath diffstat gawk socat gcc-avr
	binutils-avr avr-libc simavr gcovr qemu-system-arm qemu-system-misc
	qemu-system-x86`)

// variantToolsLayerTools is every command the tools layer's build check looks
// for.
var variantToolsLayerTools = strings.Fields(`
	file cpio zstd lz4 lzop bsdtar 7z zip xxd xorriso isohybrid
	qemu-img parted sfdisk sgdisk mkfs.vfat mkfs.ext4 mcopy mksquashfs
	swtpm swtpm_setup tpm2_getcap dtc sbsign wget fakeroot busybox depmod
	bison flex bc cmake ninja gpg uuidgen ip nc dig chrpath diffstat gawk
	socat avr-gcc avr-objcopy simavr gcovr qemu-system-aarch64
	qemu-system-avr qemu-system-x86_64`)

// variantToolCheckLoop cuts the `for tool in ... done` loop out of a variant
// Dockerfile, and fails unless the avr-libc header check follows it.
func variantToolCheckLoop(t *testing.T, dockerfile string) string {
	t.Helper()
	start := strings.Index(dockerfile, "for tool in")
	if start == -1 {
		t.Fatal("the Dockerfile has no `for tool in` loop")
	}
	loop, rest, found := strings.Cut(dockerfile[start:], "done")
	if !found {
		t.Fatal("the `for tool in` loop has no `done`")
	}
	after := strings.ReplaceAll(rest, "\\\n", " ")
	if !regexp.MustCompile(`^; *test -f /usr/lib/avr/include/avr/io\.h\n`).MatchString(after) {
		t.Error("`test -f /usr/lib/avr/include/avr/io.h` does not follow the tool loop")
	}
	return loop + "done"
}

// TestVariantDockerfiles_ToolsLayer proves the two variants that carry the
// tools layer install every package of it, and that their one tool check fails
// the build for each missing tool and names it.
func TestVariantDockerfiles_ToolsLayer(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("sh is required to run the variant tool check: %v", err)
	}
	loops := map[string]string{}
	for _, name := range []string{"go-trusted-platform.Dockerfile", "trusted-firmware.Dockerfile"} {
		t.Run(name, func(t *testing.T) {
			dockerfile := readVariantDockerfile(t, name)
			_, rest, found := strings.Cut(dockerfile, "install -y --no-install-recommends")
			installs, _, floors := strings.Cut(rest, "for floor in")
			if !found || !floors {
				t.Fatal("the Dockerfile has no install list followed by a floor loop")
			}
			installed := map[string]int{}
			for _, word := range strings.Fields(installs) {
				installed[word]++
			}
			for _, pkg := range variantToolsLayerPackages {
				if installed[pkg] != 1 {
					t.Errorf("the install list names %s %d times, want once", pkg, installed[pkg])
				}
			}

			loop := variantToolCheckLoop(t, dockerfile)
			loops[name] = loop
			script := strings.ReplaceAll(loop, "\\\n", " ")
			bin := t.TempDir()
			stub := func(t *testing.T, tool string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(bin, tool), nil, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			run := func() (string, error) {
				cmd := exec.Command(sh, "-c", script)
				cmd.Env = []string{"PATH=" + bin}
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				err := cmd.Run()
				return stderr.String(), err
			}
			for _, tool := range variantToolsLayerTools {
				stub(t, tool)
			}
			if stderr, err := run(); err != nil {
				t.Fatalf("the tool check failed with every tool on the PATH: %v\n%s", err, stderr)
			}
			for _, tool := range variantToolsLayerTools {
				t.Run("missing/"+tool, func(t *testing.T) {
					if err := os.Remove(filepath.Join(bin, tool)); err != nil {
						t.Fatal(err)
					}
					defer stub(t, tool)
					stderr, err := run()
					if err == nil {
						t.Fatalf("the tool check passed without %s", tool)
					}
					if want := tool + " is not on the PATH\n"; stderr != want {
						t.Errorf("stderr = %q, want %q", stderr, want)
					}
				})
			}
		})
	}
	if gtp, tf := loops["go-trusted-platform.Dockerfile"], loops["trusted-firmware.Dockerfile"]; gtp != tf {
		t.Errorf("the two tool checks differ:\ngo-trusted-platform:\n%s\ntrusted-firmware:\n%s", gtp, tf)
	}
}

// variantTrivyArgPattern captures the trusted-firmware variant's trivy version
// and the Go dependency floors it builds trivy with.
var variantTrivyArgPattern = regexp.MustCompile(`(?m)^ARG (TRIVY_VERSION|GO_TOOL_DEPENDENCY_FLOORS)=(.+)$`)

// TestTrustedFirmwareVariant_TrivyPinIsTheToolchainPin proves the variant builds
// toolchain.mk's trivy version from source with toolchain.mk's dependency
// floors, with the checksum database on, and downloads no release binary.
func TestTrustedFirmwareVariant_TrivyPinIsTheToolchainPin(t *testing.T) {
	dockerfile := readVariantDockerfile(t, "trusted-firmware.Dockerfile")
	args := map[string]string{}
	for _, match := range variantTrivyArgPattern.FindAllStringSubmatch(dockerfile, -1) {
		args[match[1]] = strings.Trim(strings.TrimSpace(match[2]), `"`)
	}
	toolchain, err := version.Toolchain()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TRIVY_VERSION", "GO_TOOL_DEPENDENCY_FLOORS"} {
		variant, pin := args[name], toolchain[name]
		if variant == "" || variant != pin {
			t.Errorf("trusted-firmware.Dockerfile ARG %s = %q, toolchain.mk %s = %q", name, variant, name, pin)
		}
	}
	if strings.Contains(dockerfile, "aquasecurity/trivy/releases/download") {
		t.Error("trusted-firmware.Dockerfile downloads trivy's release binary; it must build trivy from source")
	}
	if !strings.Contains(dockerfile, "COPY --from=trivy /out/trivy /usr/local/bin/trivy") {
		t.Error("trusted-firmware.Dockerfile does not copy the trivy it builds into /usr/local/bin")
	}
	for _, env := range []string{"GOSUMDB", "GONOSUMDB", "GOPRIVATE", "GOPROXY"} {
		if strings.Contains(dockerfile, env) {
			t.Errorf("trusted-firmware.Dockerfile sets %s; the trivy build keeps the default proxy and checksum database", env)
		}
	}
}

// TestXkeyAndroidVariant_PinsAndIsolatesTheKotlinServer proves the variant
// unpacks only the Kotlin server archive its sha256 pins, labels itself with
// the base image's languages plus kotlin, and runs its Serena check outside
// the image's own SERENA_HOME, so no generated configuration is published.
func TestXkeyAndroidVariant_PinsAndIsolatesTheKotlinServer(t *testing.T) {
	dockerfile := readVariantDockerfile(t, "xkey-android.Dockerfile")
	for _, pin := range []string{
		`(?m)^ARG KOTLIN_LSP_VERSION=[0-9]+\.[0-9]+\.[0-9]+$`,
		`(?m)^ARG KOTLIN_LSP_SHA256=[0-9a-f]{64}$`,
	} {
		if n := len(regexp.MustCompile(pin).FindAllString(dockerfile, -1)); n != 1 {
			t.Errorf("%d lines match %s, want one", n, pin)
		}
	}

	downloads := regexp.MustCompile(`\bcurl -[^;]*;`).FindAllStringIndex(dockerfile, -1)
	if len(downloads) != 1 {
		t.Fatalf("the Dockerfile has %d curl downloads, want one", len(downloads))
	}
	download := dockerfile[downloads[0][0]:downloads[0][1]]
	urls := regexp.MustCompile(`[a-z]+://[^"\s]+`).FindAllString(download, -1)
	if len(urls) != 1 || !strings.HasPrefix(urls[0], "https://") || !strings.Contains(urls[0], "${KOTLIN_LSP_VERSION}") {
		t.Errorf("curl downloads %q, want one https URL that contains ${KOTLIN_LSP_VERSION}", urls)
	}
	checkAt := strings.Index(dockerfile, "python3 -c 'import hashlib")
	untarAt := strings.Index(dockerfile, "tar -xzf")
	if checkAt == -1 || untarAt == -1 || !(downloads[0][0] < checkAt && checkAt < untarAt) {
		t.Errorf("want the curl, then the hashlib check, then tar -xzf; got offsets %d, %d, %d", downloads[0][0], checkAt, untarAt)
	}
	if !strings.Contains(dockerfile, `"/tmp/$archive" "${KOTLIN_LSP_SHA256}"; \`) {
		t.Error("the hashlib check does not compare the archive with ${KOTLIN_LSP_SHA256}")
	}

	base := regexp.MustCompile(`(?m)^ARG WORKER_LANGUAGES="([^"]*)"$`).FindStringSubmatch(string(Dockerfile))
	if base == nil {
		t.Fatal("the base Dockerfile does not declare ARG WORKER_LANGUAGES with a quoted default")
	}
	if want := LabelLanguages + `="` + base[1] + ` kotlin"`; !strings.Contains(dockerfile, want) {
		t.Errorf("the Dockerfile does not carry the label %s", want)
	}

	exportAt := strings.Index(dockerfile, `export HOME="$fresh_home" SERENA_HOME="$fresh_home/.serena"; \`)
	serenaAt := strings.Index(dockerfile, `"$serena_python"`)
	if exportAt == -1 || serenaAt == -1 || exportAt > serenaAt {
		t.Errorf("want HOME and SERENA_HOME exported before the first $serena_python run; got offsets %d, %d", exportAt, serenaAt)
	}
	homeAt := strings.Index(dockerfile, `image_serena_home="$SERENA_HOME"; \`)
	cleanAt := strings.Index(dockerfile, `test "$(ls -A "$image_serena_home")" = "language_servers"`)
	if homeAt == -1 || homeAt > exportAt || cleanAt < strings.LastIndex(dockerfile, `"$serena_python"`) {
		t.Errorf("want the image's SERENA_HOME kept before the export and checked after the last $serena_python run; got offsets %d, %d", homeAt, cleanAt)
	}
}
