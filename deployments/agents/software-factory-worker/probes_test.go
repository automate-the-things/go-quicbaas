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
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"
)

// untar reads an archive into name -> contents, failing on a malformed one.
func untar(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	files := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatalf("archive is not a tar stream: %v", err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("reading %s: %v", header.Name, err)
		}
		files[header.Name] = string(data)
	}
}

func TestFixtureArchive_RelativeNamesAndTheGoModRestored(t *testing.T) {
	fsys := fstest.MapFS{
		"fixtures/go/go.mod.fixture":  {Data: []byte("module example.com/fixture\n")},
		"fixtures/go/greeter.go":      {Data: []byte("package fixture\n")},
		"fixtures/yaml/greeting.yaml": {Data: []byte("greeting: hello\n")},
	}
	archive, err := fixtureArchive(fsys, "fixtures")
	if err != nil {
		t.Fatalf("fixtureArchive: %v", err)
	}
	files := untar(t, archive)
	if files["go/go.mod"] != "module example.com/fixture\n" || files["go/greeter.go"] != "package fixture\n" ||
		files["yaml/greeting.yaml"] != "greeting: hello\n" || len(files) != 3 {
		t.Fatalf("archive = %v, want the three fixtures relative to the root with go.mod.fixture as go.mod", files)
	}
	again, err := fixtureArchive(fsys, "fixtures")
	if err != nil || !bytes.Equal(archive, again) {
		t.Fatal("the same fixtures must archive to the same bytes")
	}
}

func TestFixtureArchive_RefusesAMissingRoot(t *testing.T) {
	var archiveErr *FixtureArchiveError
	_, err := fixtureArchive(fstest.MapFS{}, "no-such-root")
	if !errors.As(err, &archiveErr) || archiveErr.Root != "no-such-root" || !strings.Contains(err.Error(), "no-such-root") {
		t.Fatalf("fixtureArchive(missing root) = %v, want a FixtureArchiveError naming the root", err)
	}
}

// TestSerenaLanguageServersProbe_EveryCheckedSymbolIsInItsFixture keeps the
// probe and its fixtures in step: a fixture file renamed or a function edited
// without the probe would fail the image for a reason that is not the image's.
func TestSerenaLanguageServersProbe_EveryCheckedSymbolIsInItsFixture(t *testing.T) {
	files := untar(t, serenaFixtureArchive)
	languages := map[string]bool{}
	for _, line := range strings.Split(serenaLanguageServersProbe, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[0] != "symbol_from" {
			continue
		}
		lang, file, symbol := fields[1], fields[2], fields[3]
		languages[lang] = true
		text, ok := files[lang+"/"+file]
		if !ok {
			t.Fatalf("the probe reads %s/%s, which is not a fixture", lang, file)
		}
		if !strings.Contains(text, symbol) {
			t.Fatalf("the probe expects %s from %s/%s, which does not declare it", symbol, lang, file)
		}
	}
	for _, lang := range []string{"go", "python", "typescript", "rust", "cpp", "ruby", "bash", "markdown", "yaml"} {
		if !languages[lang] {
			t.Errorf("the probe does not check %s", lang)
		}
	}
	if _, ok := files["go/go.mod"]; !ok {
		t.Fatal("the Go fixture must be a module: go/go.mod is missing from the archive")
	}
}

func TestProbes_SerenaLanguageServersRunAsALaneDoes(t *testing.T) {
	for _, p := range Probes() {
		if p.Script != serenaLanguageServersProbe {
			continue
		}
		if !p.Sandboxed || !p.NetworkNone || p.PidsLimit != 0 || !bytes.Equal(p.Stdin, serenaFixtureArchive) {
			t.Fatalf("the serena language-server probe must run sandboxed, offline, fed its fixtures, got %+v", p)
		}
		return
	}
	t.Fatal("no probe runs serena against the language fixtures")
}

// TestProbes_GitRefusesCredentialsInURLOffline pins that the image check runs
// the credentials-in-URL probe, and with no network: git's refusal must come
// before any connection is attempted.
func TestProbes_GitRefusesCredentialsInURLOffline(t *testing.T) {
	for _, p := range Probes() {
		if p.Script != gitURLUserinfoRefusalProbe {
			continue
		}
		if !p.NetworkNone {
			t.Fatalf("the credentials-in-URL probe must run offline, got %+v", p)
		}
		return
	}
	t.Fatal("no probe proves git refuses a remote URL that carries a credential")
}

// runGitCredentialsInURLProbe runs the probe's script against the host's git
// with systemConfig as git's system configuration and no global or user
// configuration, as the image's git would read them.
// gitProbeDeadline bounds one run of the credentials-in-URL probe on the host.
// Every request it makes is to its own loopback fixture, so a run that needs
// longer is hung, not slow.
const gitProbeDeadline = 60 * time.Second

// runGitCredentialsInURLProbe runs the probe's script against the host's git
// with systemConfig as git's system configuration and no global or user
// configuration, as the image's git would read them.
func runGitCredentialsInURLProbe(t *testing.T, systemConfig string) (string, error) {
	t.Helper()
	return runGitCredentialsInURLProbeIgnoring(t, systemConfig, "")
}

// runGitCredentialsInURLProbeIgnoring runs the probe as runGitCredentialsInURLProbe
// does, and with ignoredKey set, through a git wrapper that clears every
// `-c <ignoredKey>=...` it is given: a git that ignores that way of
// authenticating. The run has a deadline and no proxy from the host, so it
// never waits on a resolver or a proxy: the probe talks only to its loopback
// fixture.
func runGitCredentialsInURLProbeIgnoring(t *testing.T, systemConfig, ignoredKey string) (string, error) {
	t.Helper()
	if ignoredKey == "" {
		return runGitCredentialsInURLProbeWrapped(t, systemConfig, nil)
	}
	return runGitCredentialsInURLProbeWrapped(t, systemConfig, func(realGit string) string {
		return "#!/bin/sh\nfor a do\n  shift\n  case \"$a\" in " + ignoredKey + "=*) a=" + ignoredKey + "= ;; esac\n  set -- \"$@\" \"$a\"\ndone\nexec '" + realGit + "' \"$@\"\n"
	})
}

// runGitCredentialsInURLProbeWrapped runs the probe as runGitCredentialsInURLProbe
// does and, with wrapper set, puts the shell script wrapper(realGit) first on
// the PATH as git: a git that misbehaves in the way the wrapper scripts. extraEnv
// is added to the probe's environment.
func runGitCredentialsInURLProbeWrapped(t *testing.T, systemConfig string, wrapper func(realGit string) string, extraEnv ...string) (string, error) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skipf("git is not on the PATH: %v", err)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("python3, the probe's loopback fixture, is not on the PATH: %v", err)
	}
	dir := t.TempDir()
	system := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(system, []byte(systemConfig), 0o600); err != nil {
		t.Fatalf("write the system git configuration %s: %v", system, err)
	}
	path := os.Getenv("PATH")
	if wrapper != nil {
		bin := filepath.Join(dir, "bin")
		if err := os.Mkdir(bin, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", bin, err)
		}
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper(realGit)), 0o700); err != nil {
			t.Fatalf("write the git wrapper: %v", err)
		}
		path = bin + string(os.PathListSeparator) + path
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitProbeDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-ec", gitURLUserinfoRefusalProbe)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch strings.ToLower(key) {
		case "http_proxy", "https_proxy", "all_proxy", "no_proxy", "path":
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env,
		"PATH="+path,
		"GIT_CONFIG_SYSTEM="+system,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=",
		"GIT_TERMINAL_PROMPT=0",
		"HOME="+dir,
		"TMPDIR="+dir,
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("the probe did not finish within %s: %s", gitProbeDeadline, out)
	}
	return string(out), err
}

// TestGitCredentialsInURLProbe_PassesWithTheRefusal drives the probe against a
// git whose system configuration sets transfer.credentialsInUrl=die: the
// credentialed ls-remote fails with git's error, and the helper and header
// paths are not refused.
func TestGitCredentialsInURLProbe_PassesWithTheRefusal(t *testing.T) {
	out, err := runGitCredentialsInURLProbe(t, "[transfer]\n\tcredentialsInUrl = die\n")
	if err != nil {
		t.Fatalf("the probe failed against a git that refuses credentials in URLs: %v\n%s", err, out)
	}
	if !strings.Contains(out, "git refuses credentials in URLs; helpers and headers authenticate") {
		t.Fatalf("the probe did not reach its end: %s", out)
	}
}

// TestGitCredentialsInURLProbe_FailsWithoutTheRefusal drives the probe against
// a git with no transfer.credentialsInUrl setting, and with the setting at
// warn: the probe must fail, so an image that lost the setting cannot pass.
func TestGitCredentialsInURLProbe_FailsWithoutTheRefusal(t *testing.T) {
	for name, config := range map[string]string{
		"unset": "",
		"warn":  "[transfer]\n\tcredentialsInUrl = warn\n",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := runGitCredentialsInURLProbe(t, config)
			if err == nil {
				t.Fatalf("the probe passed against a git that does not refuse credentials in URLs: %s", out)
			}
			if !strings.Contains(out, "does not set transfer.credentialsInUrl=die") {
				t.Fatalf("the probe failed for another reason: %v\n%s", err, out)
			}
		})
	}
}

// TestGitCredentialsInURLProbe_FailsWhenGitAcceptsTheURL drives the probe's
// ls-remote check on its own: with the system setting present but overridden
// to allow by the environment, git accepts the credentialed URL and the probe must refuse that.
func TestGitCredentialsInURLProbe_FailsWhenGitAcceptsTheURL(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "transfer.credentialsInUrl")
	t.Setenv("GIT_CONFIG_VALUE_0", "allow")
	out, err := runGitCredentialsInURLProbe(t, "[transfer]\n\tcredentialsInUrl = die\n")
	if err == nil {
		t.Fatalf("the probe passed although git accepted a credentialed URL: %s", out)
	}
	if !strings.Contains(out, "credentialed URL") && !strings.Contains(out, "accepted a remote URL") {
		t.Fatalf("the probe failed for another reason: %v\n%s", err, out)
	}
}

// TestGitCredentialsInURLProbe_FailsWhenAnAuthenticationMethodIsIgnored drives
// the probe against a git that drops one way of authenticating: the loopback
// fixture then records no authorization (or not the expected one) for that
// method, and the probe must fail on that method alone (go-quicbaas#3605).
func TestGitCredentialsInURLProbe_FailsWhenAnAuthenticationMethodIsIgnored(t *testing.T) {
	for key, want := range map[string]string{
		"credential.helper": "did not send the credential helper's answer as HTTP Basic authorization",
		"http.extraHeader":  "did not send http.extraHeader's authorization",
	} {
		t.Run(key, func(t *testing.T) {
			out, err := runGitCredentialsInURLProbeIgnoring(t, "[transfer]\n\tcredentialsInUrl = die\n", key)
			if err == nil {
				t.Fatalf("the probe passed against a git that ignores %s: %s", key, out)
			}
			if !strings.Contains(out, want) {
				t.Fatalf("the probe failed for another reason than %s: %v\n%s", key, err, out)
			}
		})
	}
}

// TestGitCredentialsInURLProbe_FailsWhenGitConnectsBeforeRefusing drives the
// probe against a git that contacts the remote of a credentialed URL, with the
// credential stripped so its request carries no Authorization and the fixture
// answers it 401, and only then prints git's plaintext-credentials refusal:
// the probe must fail on the connection, not take the refusal at its word.
func TestGitCredentialsInURLProbe_FailsWhenGitConnectsBeforeRefusing(t *testing.T) {
	out, err := runGitCredentialsInURLProbeWrapped(t, "[transfer]\n\tcredentialsInUrl = die\n", func(realGit string) string {
		return "#!/bin/sh\nfor a do\n  case \"$a\" in http://*@*)\n    u=${a#http://*@}\n    '" + realGit + "' -c credential.helper= ls-remote \"http://$u\" >/dev/null 2>&1 || true\n    echo \"fatal: URL 'http://<redacted>@$u' uses plaintext credentials, set transfer.credentialsInUrl to allow\" >&2\n    exit 128;;\n  esac\ndone\nexec '" + realGit + "' \"$@\"\n"
	})
	if err == nil {
		t.Fatalf("the probe passed against a git that connected to the remote before refusing the credentialed URL: %s", out)
	}
	if !strings.Contains(out, "git connected to the remote before refusing the credentialed URL") {
		t.Fatalf("the probe failed for another reason than the connection: %v\n%s", err, out)
	}
}


// TestGitCredentialsInURLProbe_FailsWhenAGitCallStalls drives the probe against
// a git that never returns from one of the probe's three ls-remote calls: the
// probe's own bound must end it and report the timeout as a failure of that
// call, well within the host test's deadline.
func TestGitCredentialsInURLProbe_FailsWhenAGitCallStalls(t *testing.T) {
	for name, tc := range map[string]struct{ arg, want string }{
		"credentialed URL":  {"http://*@*", "ls-remote of the credentialed URL did not finish"},
		"credential helper": {"credential.helper=!*", "ls-remote with the credential helper did not finish"},
		"http.extraHeader":  {"http.extraHeader=*", "ls-remote with http.extraHeader did not finish"},
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			out, err := runGitCredentialsInURLProbeWrapped(t, "[transfer]\n\tcredentialsInUrl = die\n", func(realGit string) string {
				return "#!/bin/sh\nfor a do\n  case \"$a\" in " + tc.arg + ") exec sleep 600;; esac\ndone\nexec '" + realGit + "' \"$@\"\n"
			}, "PROBE_GIT_TIMEOUT=1")
			if err == nil {
				t.Fatalf("the probe passed against a git that stalls on the %s call: %s", name, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("the probe failed for another reason than the stalled %s call: %v\n%s", name, err, out)
			}
			if elapsed := time.Since(start); elapsed > 20*time.Second {
				t.Fatalf("the probe took %s to give up on the stalled %s call", elapsed, name)
			}
		})
	}
}

// TestProbes_SerenaTypeScriptInstallationIsUnderSerenaHome pins the probe's
// check that serena's TypeScript installation, where serena pins tsserver for
// an untrusted project, is under $SERENA_HOME before any language runs, and
// that a download into $SERENA_HOME fails a language as one into HOME does.
func TestProbes_SerenaTypeScriptInstallationIsUnderSerenaHome(t *testing.T) {
	script := serenaLanguageServersProbe
	const tsLib = `ts_lib="$SERENA_HOME/language_servers/static/TypeScriptLanguageServer/ts-lsp/node_modules/typescript/lib"`
	libAt := strings.Index(script, tsLib)
	checkAt := strings.Index(script, `[ ! -d "$ts_lib" ]`)
	firstRead := strings.Index(script, "\nsymbol_from ")
	if libAt == -1 || checkAt == -1 || firstRead == -1 || libAt > checkAt || checkAt > firstRead {
		t.Fatalf("want the ts-lsp lib dir under $SERENA_HOME checked before the first symbol_from; got offsets %d, %d, %d", libAt, checkAt, firstRead)
	}
	for _, want := range []string{
		`touch "$home/marker"`,
		`find "$home" -path '*/language_servers/*' -type f -newer "$home/marker"`,
		`find -L "$SERENA_HOME/language_servers" -type f -newer "$home/marker"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the serena language-server probe does not check downloads with %q", want)
		}
	}
}
