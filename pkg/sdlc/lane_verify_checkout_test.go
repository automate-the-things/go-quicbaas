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
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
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

func (h *hostLaneRunner) Exec(ctx context.Context, argv []string) (*orchestration.ExecResult, error) {
	h.calls = append(h.calls, append([]string(nil), argv...))
	if h.drop != nil && h.drop(argv) {
		return &orchestration.ExecResult{}, nil
	}
	return runOnHost(ctx, h.dir, nil, argv, h.keep)
}

// runOnHost runs argv in dir with env added and returns what it did; a
// command that could not start is an error.
func runOnHost(ctx context.Context, dir string, env []string, argv []string, keep int) (*orchestration.ExecResult, error) {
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
	return &orchestration.ExecResult{ExitCode: code, Stdout: out, Stderr: stderr.String()}, nil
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
			exec: func(s *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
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
