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

package sdlc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/nsswrapper"
)

// hostLaneRunner runs each argv on the host in dir, as the lane's job
// container runs it in the clone. keep, when positive, keeps only the last
// keep bytes of stdout, as the command session does. drop, when set, answers
// a matching argv with success without running it.
type hostLaneRunner struct {
	dir   string
	keep  int
	drop  func(argv []string) bool
	calls [][]string
}

func (h *hostLaneRunner) Exec(ctx context.Context, argv []string) (*container.ExecResult, error) {
	h.calls = append(h.calls, append([]string(nil), argv...))
	if h.drop != nil && h.drop(argv) {
		return &container.ExecResult{}, nil
	}
	return runOnHost(ctx, h.dir, nil, argv, h.keep)
}

// runOnHost runs argv in dir with env added and returns what it did; a
// command that could not start is an error.
func runOnHost(ctx context.Context, dir string, env []string, argv []string, keep int) (*container.ExecResult, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, err
		}
		code = exitErr.ExitCode()
	}
	out := stdout.String()
	if keep > 0 && len(out) > keep {
		out = out[len(out)-keep:]
	}
	return &container.ExecResult{ExitCode: code, Stdout: out, Stderr: stderr.String()}, nil
}

// requireLanePrograms skips the test when a program it runs is absent.
func requireLanePrograms(t *testing.T, programs ...string) {
	t.Helper()
	for _, bin := range programs {
		if _, err := os.Stat(bin); err != nil {
			t.Skipf("%s not present: %v", bin, err)
		}
	}
}

// laneHostGitEnv keeps the host's system and global config out of the
// fixture's git commands.
var laneHostGitEnv = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}

// laneHostGit runs git in dir with stdin and returns its stdout, failing the
// test on a non-zero exit.
func laneHostGit(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(laneGitPath, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), laneHostGitEnv...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr.String())
	}
	return stdout.String()
}

// laneCheckoutFixture is a factory checkout on the host: a bare repository
// with one commit on main, cloned by cloner.Checkout with a signing key, and
// one lane commit on top signed by that key.
type laneCheckoutFixture struct {
	clone, mainSHA, tipSHA, signers, keygen, publicKey string
	name, email                                        string
}

func newLaneCheckoutFixture(t *testing.T) laneCheckoutFixture {
	t.Helper()
	requireLanePrograms(t, laneEnvPath, laneGitPath)
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil || !path.IsAbs(keygen) {
		t.Skipf("ssh-keygen not present: %v", err)
	}
	root := t.TempDir()
	// Stock ssh-keygen exits for a uid with no passwd entry, as CI's is.
	for _, kv := range nsswrapper.Env(t, root) {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}

	keyFile := filepath.Join(root, "agent_key")
	if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-C", "lane-test", "-f", keyFile).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	pub, err := os.ReadFile(keyFile + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	publicKey := strings.TrimSpace(string(pub))

	seed := filepath.Join(root, "seed")
	laneHostGit(t, root, "", "init", "-q", "-b", "main", seed)
	for name, body := range map[string]string{".gitignore": "out/\n", "go.mod": "module example.test/api\n"} {
		if err := os.WriteFile(filepath.Join(seed, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	laneHostGit(t, seed, "", "add", ".")
	laneHostGit(t, seed, "", "-c", "user.name=main", "-c", "user.email=main@example.test", "-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "main")
	bare := filepath.Join(root, "origin.git")
	laneHostGit(t, root, "", "clone", "-q", "--bare", seed, bare)
	mainSHA := strings.TrimSpace(laneHostGit(t, bare, "", "rev-parse", "main"))

	// The factory's checkout, with the container's checkout root mapped to
	// a host directory.
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	spec := testWorkspaceSpec(t, true)
	spec.Project.RepoURL = bare
	spec.SigningKey = publicKey
	containerRoot := spec.CheckoutRoot
	project := testOrchProject()
	c := &cloner{
		gitSteps: gitSteps{
			exec: func(s *container.ExecSpec) (*container.ExecResult, error) {
				dir := s.WorkDir
				if dir == containerRoot || strings.HasPrefix(dir, containerRoot+"/") {
					dir = filepath.Join(work, strings.TrimPrefix(dir, containerRoot))
				} else {
					t.Fatalf("checkout ran in %q, outside the checkout root %q", dir, containerRoot)
				}
				env := append([]string(nil), laneHostGitEnv...)
				for k, v := range s.Env {
					env = append(env, k+"="+v)
				}
				return runOnHost(context.Background(), dir, env, s.Cmd, 0)
			},
			taskID: testTask,
		},
		project: project,
		spec:    spec,
	}
	if err := c.Checkout(); err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	clone := filepath.Join(work, spec.Project.Name)

	// The worker's commit, signed with the attempt's key: the clone's own
	// config names the key as key::<public key>, which signs through an
	// agent, so the private key file is named on the command line instead.
	if err := os.MkdirAll(filepath.Join(clone, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "pkg", "x.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	laneHostGit(t, clone, "", "add", "pkg/x.go")
	laneHostGit(t, clone, "", "-c", "user.signingkey="+keyFile, "commit", "-q", "-m", "feat: x\n\nRefs #1")
	tipSHA := strings.TrimSpace(laneHostGit(t, clone, "", "rev-parse", "HEAD"))

	email := project.Git.Author.Email
	signers := filepath.Join(root, "allowed_signers")
	if err := os.WriteFile(signers, []byte(email+` namespaces="git" `+publicKey+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return laneCheckoutFixture{clone: clone, mainSHA: mainSHA, tipSHA: tipSHA, signers: signers, keygen: keygen,
		publicKey: publicKey, name: project.Git.Author.Name, email: email}
}

// provenanceInput checks the lane commit with the checkout's identity set.
func (fx laneCheckoutFixture) provenanceInput() LaneProvenanceInput {
	return LaneProvenanceInput{
		BaseRef:             fx.mainSHA,
		TipSHA:              fx.tipSHA,
		AllowedSignersPath:  fx.signers,
		SSHKeygenPath:       fx.keygen,
		AgentEmail:          fx.email,
		TrustedSignerKeys:   []string{fx.publicKey},
		CheckoutAuthorName:  fx.name,
		CheckoutAuthorEmail: fx.email,
		CheckoutSigningKey:  fx.publicKey,
	}
}

// TestLaneProvenance_AFactoryCheckoutPassesItsRepoConfig runs the check on a
// clone cloner.Checkout made with a signing key: the identity it wrote
// passes with the matching fields, and the same clone is refused as
// repo_config without them.
func TestLaneProvenance_AFactoryCheckoutPassesItsRepoConfig(t *testing.T) {
	fx := newLaneCheckoutFixture(t)
	ctx := context.Background()

	v, err := VerifyLaneProvenance(ctx, &hostLaneRunner{dir: fx.clone}, fx.provenanceInput())
	if err != nil || !v.Passed {
		t.Fatalf("verdict = %+v, err = %v; want the factory checkout to pass", v, err)
	}

	in := fx.provenanceInput()
	in.CheckoutAuthorName, in.CheckoutAuthorEmail, in.CheckoutSigningKey = "", "", ""
	r := &hostLaneRunner{dir: fx.clone}
	v, err = VerifyLaneProvenance(ctx, r, in)
	if err != nil || v.Passed || v.Check != LaneProvenanceRepoConfig || !strings.Contains(v.Detail, "user.name") {
		t.Fatalf("verdict = %+v, err = %v; want repo_config on user.name without the checkout fields", v, err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("ran %d commands, want the config read only", len(r.calls))
	}
}

// buildingVerifier passes every command and, like a build, leaves one
// ignored and one untracked file in the clone.
type buildingVerifier struct {
	clone string
}

func (b buildingVerifier) Verify(_ context.Context, criteria []orchestration.ReviewCriterion) ([]orchestration.ValidationResult, bool, error) {
	if err := os.MkdirAll(filepath.Join(b.clone, "out"), 0o755); err != nil {
		return nil, false, err
	}
	for _, name := range []string{filepath.Join("out", "api.bin"), "coverage.txt"} {
		if err := os.WriteFile(filepath.Join(b.clone, name), []byte("built\n"), 0o644); err != nil {
			return nil, false, err
		}
	}
	results := make([]orchestration.ValidationResult, 0, len(criteria))
	for _, c := range criteria {
		results = append(results, orchestration.ValidationResult{Name: c.Name, Passed: true, Message: "ok"})
	}
	return results, true, nil
}

// TestRunLaneVerifyGates_ASecondRunOnTheSameCloneIsNotRefused runs the gates
// twice on one factory checkout whose verify commands leave an ignored and
// an untracked file: the clean after the commands lets the second run pass.
// The same two runs with the clean dropped refuse the second as clean_clone,
// which is the fault the clean removes.
func TestRunLaneVerifyGates_ASecondRunOnTheSameCloneIsNotRefused(t *testing.T) {
	isClean := func(argv []string) bool {
		n := len(argv)
		return n >= 3 && argv[n-3] == "clean" && argv[n-2] == "-ffdx" && argv[n-1] == "-q"
	}
	for _, tc := range []struct {
		name      string
		dropClean bool
	}{
		{"with the clean", false},
		{"with the clean dropped", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLaneCheckoutFixture(t)
			p := fx.provenanceInput()
			in := LaneVerifyInput{
				TipSHA:              fx.tipSHA,
				LaneBaseRef:         p.BaseRef,
				MainSHA:             fx.mainSHA,
				AllowedSignersPath:  p.AllowedSignersPath,
				SSHKeygenPath:       p.SSHKeygenPath,
				AgentEmail:          p.AgentEmail,
				TrustedSignerKeys:   p.TrustedSignerKeys,
				CheckoutAuthorName:  p.CheckoutAuthorName,
				CheckoutAuthorEmail: p.CheckoutAuthorEmail,
				CheckoutSigningKey:  p.CheckoutSigningKey,
				Commands:            []string{"make test"},
			}
			r := &hostLaneRunner{dir: fx.clone}
			if tc.dropClean {
				r.drop = isClean
			}
			v := buildingVerifier{clone: fx.clone}
			ctx := context.Background()

			first, err := RunLaneVerifyGates(ctx, r, v, in)
			if err != nil || !first.Passed || first.MainSHA != fx.mainSHA {
				t.Fatalf("first run: verdict = %+v, err = %v; want a pass on main %s", first, err, fx.mainSHA)
			}
			if last := r.calls[len(r.calls)-1]; strings.Join(last[len(last)-4:], " ") != "read-tree -u --reset "+fx.tipSHA {
				t.Fatalf("first run ended with %q, want the tip checked out again", last)
			}
			second, err := RunLaneVerifyGates(ctx, r, v, in)
			if err != nil {
				t.Fatalf("second run: err = %v", err)
			}
			if !tc.dropClean {
				if !second.Passed {
					t.Fatalf("second run: verdict = %+v, want a pass", second)
				}
				if _, err := os.Stat(filepath.Join(fx.clone, "out", "api.bin")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the ignored build output is still in the clone: %v", err)
				}
				return
			}
			if second.Passed || second.Gate != LaneGateProvenance || second.Check != string(LaneProvenanceCleanClone) {
				t.Fatalf("second run with the clean dropped: verdict = %+v, want refused as clean_clone", second)
			}
		})
	}
}

// TestLaneIndexFlagsVerdict_ALargeIndexIsReadThroughABoundedAnswer builds a
// real index whose `ls-files -v` listing is over 1 MiB, with no file per
// entry on disk, and reads it through a runner that keeps only the last
// 1 MiB of stdout, as the command session does: it reads clean, and the
// first entry flagged assume-unchanged, then skip-worktree, is refused as
// clean_clone naming that entry.
func TestLaneIndexFlagsVerdict_ALargeIndexIsReadThroughABoundedAnswer(t *testing.T) {
	requireLanePrograms(t, laneEnvPath, laneGitPath, "/bin/sh", "/usr/bin/wc", "/usr/bin/grep", "/usr/bin/head")
	const (
		entries = 16000
		keep    = 1 << 20
	)
	dir := t.TempDir()
	laneHostGit(t, dir, "", "init", "-q")
	blob := strings.TrimSpace(laneHostGit(t, dir, "generated\n", "hash-object", "-w", "--stdin"))
	entryPath := func(i int) string {
		return fmt.Sprintf("pkg/generated/%s/file-%06d.go", strings.Repeat("d", 40), i)
	}
	var info strings.Builder
	for i := 0; i < entries; i++ {
		fmt.Fprintf(&info, "100644 %s\t%s\n", blob, entryPath(i))
	}
	laneHostGit(t, dir, info.String(), "update-index", "--add", "--index-info")
	tree := strings.TrimSpace(laneHostGit(t, dir, "", "write-tree"))
	tip := strings.TrimSpace(laneHostGit(t, dir, "", "-c", "user.name=t", "-c", "user.email=t@example.test",
		"-c", "commit.gpgsign=false", "commit-tree", tree, "-m", "large index"))
	if listing := laneHostGit(t, dir, "", "ls-files", "-v"); len(listing) <= keep {
		t.Fatalf("the ls-files -v listing is %d bytes, want over %d, or this test proves nothing", len(listing), keep)
	}

	ctx := context.Background()
	r := &hostLaneRunner{dir: dir, keep: keep}
	if got, err := laneIndexFlagsVerdict(ctx, r, tip); err != nil || got != nil {
		t.Fatalf("clean index: verdict = %+v, err = %v; want clean", got, err)
	}

	first := entryPath(0)
	for _, tc := range []struct{ set, unset, flag string }{
		{"--assume-unchanged", "--no-assume-unchanged", "assume-unchanged"},
		{"--skip-worktree", "--no-skip-worktree", "skip-worktree"},
	} {
		laneHostGit(t, dir, "", "update-index", tc.set, "--", first)
		got, err := laneIndexFlagsVerdict(ctx, r, tip)
		want := first + " is flagged " + tc.flag + " in the index"
		if err != nil || got == nil || got.Check != LaneProvenanceCleanClone || got.Detail != want {
			t.Fatalf("%s: verdict = %+v, err = %v; want clean_clone %q", tc.flag, got, err, want)
		}
		laneHostGit(t, dir, "", "update-index", tc.unset, "--", first)
	}
}
