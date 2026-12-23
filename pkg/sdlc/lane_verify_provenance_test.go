package sdlc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// fakeProvenanceRunner answers each argv from a table keyed by the argv
// joined with spaces, and records every argv it is asked to run.
type fakeProvenanceRunner struct {
	results map[string]*orchestration.ExecResult
	errs    map[string]error
	calls   [][]string
}

func (f *fakeProvenanceRunner) Exec(_ context.Context, cmd []string) (*orchestration.ExecResult, error) {
	f.calls = append(f.calls, append([]string(nil), cmd...))
	key := strings.Join(cmd, " ")
	if err, ok := f.errs[key]; ok {
		return nil, err
	}
	if res, ok := f.results[key]; ok {
		return res, nil
	}
	return &orchestration.ExecResult{ExitCode: 0}, nil
}

func provenanceTestKey(t *testing.T) (authorized, fingerprint string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh public key: %v", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))), ssh.FingerprintSHA256(sshPub)
}

// TestSF_VG_02_Provenance covers SF-VG-02: the lane tip is verified in its
// job container for a clean clone, then every commit of base..tip for a
// trusted signature, the agent author and no AI-attribution trailer.
func TestSF_VG_02_Provenance(t *testing.T) {
	const (
		base    = "origin/main"
		tip     = "1111111111111111111111111111111111111111"
		c2      = "2222222222222222222222222222222222222222"
		signers = "/work/.lane/allowed_signers"
		keygen  = "/usr/bin/ssh-keygen"
		agent   = "agent@example.test"
	)
	trusted, trustedFP := provenanceTestKey(t)
	_, otherFP := provenanceTestKey(t)
	rangeSpec := base + ".." + tip

	// pinned is the prefix of every git argv the check runs: the replace
	// refs, grafts, hooks and fsmonitor of the clone are all pinned off, as
	// are system, global and environment config, the locale and the binary.
	pinned := func(args ...string) []string {
		return append([]string{"/usr/bin/env", "-u", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_COUNT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=/dev/null", "LC_ALL=C",
			"/usr/bin/git", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.filemode=true"}, args...)
	}
	argvConfig := pinned("config", "--local", "--name-only", "--list")
	argvShallow := pinned("rev-parse", "--is-shallow-repository")
	argvHead := pinned("rev-parse", "HEAD")
	argvStatus := pinned("status", "--porcelain=v1", "--untracked-files=all", "--ignored")
	const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	argvEmptyTree := pinned("hash-object", "-t", "tree", "/dev/null")
	argvTreeStat := pinned("diff-tree", "-r", "--no-renames", "--shortstat", emptyTree, tip)
	// The index is read through a fixed script that answers in two lines
	// at most, however large the listing is.
	const indexScript = `n=$("$@" | /usr/bin/wc -l); { "$@"; printf 'X %d %d\n' "$?" "$n"; } | /usr/bin/grep -av '^H ' | /usr/bin/head -n 2`
	argvIndex := append([]string{"/usr/bin/env", "LC_ALL=C", "/bin/sh", "-c", indexScript, "lane-index"}, pinned("ls-files", "-v")...)
	argvCount := pinned("rev-list", "--count", rangeSpec)
	argvSig := pinned("-c", "gpg.format=ssh", "-c", "gpg.ssh.program="+keygen,
		"-c", "gpg.ssh.allowedSignersFile="+signers, "log", "--format=%H%x1f%G?%x1f%ae%x1f%GF", rangeSpec)
	argvBody := pinned("log", "-z", "--format=%H%x1f%B", rangeSpec)
	key := func(argv []string) string { return strings.Join(argv, " ") }

	sigLine := func(sha, g, email, fp string) string {
		return sha + "\x1f" + g + "\x1f" + email + "\x1f" + fp
	}
	cleanResults := func() map[string]*orchestration.ExecResult {
		return map[string]*orchestration.ExecResult{
			key(argvConfig):    {Stdout: "core.repositoryformatversion\ncore.filemode\ncore.bare\ncore.logallrefupdates\nremote.origin.url\nremote.origin.fetch\nbranch.main.remote\nbranch.main.merge\n"},
			key(argvShallow):   {Stdout: "false\n"},
			key(argvHead):      {Stdout: strings.ToUpper(tip) + "\n"},
			key(argvStatus):    {Stdout: ""},
			key(argvEmptyTree): {Stdout: emptyTree + "\n"},
			key(argvTreeStat):  {Stdout: " 2 files changed, 9 insertions(+)\n"},
			key(argvIndex):     {Stdout: "X 0 2\n"},
			key(argvCount):     {Stdout: "2\n"},
			key(argvSig): {Stdout: sigLine(tip, "G", agent, trustedFP) + "\n" +
				sigLine(c2, "G", " Agent@Example.TEST ", trustedFP) + "\n"},
			key(argvBody): {Stdout: tip + "\x1ffeat: one\n\nRefs #1\n\x00" +
				c2 + "\x1ffeat: two\n\nRefs #1\n\x00"},
		}
	}
	input := func() LaneProvenanceInput {
		return LaneProvenanceInput{
			BaseRef:            base,
			TipSHA:             tip,
			AllowedSignersPath: signers,
			SSHKeygenPath:      keygen,
			AgentEmail:         agent,
			TrustedSignerKeys:  []string{"not a key", trusted},
		}
	}

	t.Run("clean tip passes with the ten argv exact", func(t *testing.T) {
		r := &fakeProvenanceRunner{results: cleanResults()}
		v, err := VerifyLaneProvenance(context.Background(), r, input())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !v.Passed || v.Check != "" {
			t.Fatalf("verdict = %+v, want pass", v)
		}
		want := [][]string{argvConfig, argvShallow, argvHead, argvStatus, argvEmptyTree, argvTreeStat, argvIndex, argvCount, argvSig, argvBody}
		if !reflect.DeepEqual(r.calls, want) {
			t.Fatalf("calls = %q\nwant %q", r.calls, want)
		}
	})

	t.Run("a shallow clone is refused before any history is read", func(t *testing.T) {
		res := cleanResults()
		res[key(argvShallow)] = &orchestration.ExecResult{Stdout: "true\n"}
		r := &fakeProvenanceRunner{results: res}
		v, err := VerifyLaneProvenance(context.Background(), r, input())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if v.Passed || v.Check != LaneProvenanceShallowClone {
			t.Fatalf("verdict = %+v, want refused as a shallow clone", v)
		}
		if want := [][]string{argvConfig, argvShallow}; !reflect.DeepEqual(r.calls, want) {
			t.Fatalf("calls = %q\nwant %q", r.calls, want)
		}
	})

	t.Run("a human co-author passes", func(t *testing.T) {
		res := cleanResults()
		res[key(argvBody)] = &orchestration.ExecResult{Stdout: tip +
			"\x1ffeat: one\n\nCo-Authored-By: Jane Doe <jane@example.test>\nRefs #1\n\x00" +
			c2 + "\x1ffeat: two\n\x00"}
		v, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
		if err != nil || !v.Passed {
			t.Fatalf("verdict = %+v, err = %v; want pass", v, err)
		}
	})

	refusals := []struct {
		name   string
		mutate func(map[string]*orchestration.ExecResult)
		check  LaneProvenanceCheck
		commit string
		calls  int
	}{
		{"HEAD not the tip", func(m map[string]*orchestration.ExecResult) {
			m[key(argvHead)] = &orchestration.ExecResult{Stdout: c2 + "\n"}
		}, LaneProvenanceCleanClone, "", 3},
		{"dirty file", func(m map[string]*orchestration.ExecResult) {
			m[key(argvStatus)] = &orchestration.ExecResult{Stdout: " M pkg/x.go\n"}
		}, LaneProvenanceCleanClone, "", 4},
		{"untracked file", func(m map[string]*orchestration.ExecResult) {
			m[key(argvStatus)] = &orchestration.ExecResult{Stdout: "?? scratch.txt\n"}
		}, LaneProvenanceCleanClone, "", 4},
		{"ignored file", func(m map[string]*orchestration.ExecResult) {
			m[key(argvStatus)] = &orchestration.ExecResult{Stdout: "!! hidden_test.go\n"}
		}, LaneProvenanceCleanClone, "", 4},
		{"assume-unchanged file", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "h pkg/x.go\nX 0 2\n"}
		}, LaneProvenanceCleanClone, "", 7},
		{"skip-worktree file", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "S go.mod\nX 0 2\n"}
		}, LaneProvenanceCleanClone, "", 7},
		{"assume-unchanged and skip-worktree file", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "s pkg/x.go\nX 0 2\n"}
		}, LaneProvenanceCleanClone, "", 7},
		{"zero commits", func(m map[string]*orchestration.ExecResult) {
			m[key(argvCount)] = &orchestration.ExecResult{Stdout: "0\n"}
		}, LaneProvenanceEmptyRange, "", 8},
		{"signature not good", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "G", agent, trustedFP) + "\n" +
				sigLine(c2, "U", agent, trustedFP) + "\n"}
		}, LaneProvenanceSignature, c2, 9},
		{"unsigned", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "N", agent, "") + "\n" +
				sigLine(c2, "G", agent, trustedFP) + "\n"}
		}, LaneProvenanceSignature, tip, 9},
		{"signer key not trusted", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "G", agent, trustedFP) + "\n" +
				sigLine(c2, "G", agent, otherFP) + "\n"}
		}, LaneProvenanceSignature, c2, 9},
		{"author not the agent", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "G", "human@example.test", trustedFP) + "\n" +
				sigLine(c2, "G", agent, trustedFP) + "\n"}
		}, LaneProvenanceAuthor, tip, 9},
		{"signature checked before author", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "B", "human@example.test", trustedFP) + "\n" +
				sigLine(c2, "G", agent, trustedFP) + "\n"}
		}, LaneProvenanceSignature, tip, 9},
		{"co-author naming Claude", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: tip + "\x1ffeat: one\n\x00" +
				c2 + "\x1ffeat: two\n\nCo-Authored-By: Claude <noreply@example.test>\n\x00"}
		}, LaneProvenanceAttributionTrailer, c2, 10},
		{"generated-with footer", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: tip +
				"\x1ffeat: one\n\nGenerated with Claude Code\n\x00" + c2 + "\x1ffeat: two\n\x00"}
		}, LaneProvenanceAttributionTrailer, tip, 10},
		{"a record separator in the message hides no trailer", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: tip +
				"\x1ffeat: one\n\x1e\nCo-Authored-By: Claude <noreply@example.test>\n\x00" + c2 + "\x1ffeat: two\n\x00"}
		}, LaneProvenanceAttributionTrailer, tip, 10},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			res := cleanResults()
			tc.mutate(res)
			r := &fakeProvenanceRunner{results: res}
			v, err := VerifyLaneProvenance(context.Background(), r, input())
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if v.Passed || v.Check != tc.check || v.Commit != tc.commit {
				t.Fatalf("verdict = %+v, want check %q commit %q", v, tc.check, tc.commit)
			}
			if v.Detail == "" {
				t.Fatalf("verdict %+v carries no detail", v)
			}
			if len(r.calls) != tc.calls {
				t.Fatalf("ran %d commands, want %d", len(r.calls), tc.calls)
			}
		})
	}

	// The clone's own config is read before anything else, and any key a
	// fresh clone does not write refuses the lane with no further command:
	// a config that names the signature program, includes another file or
	// runs a filter could change what the checks below see.
	repoConfigRefusals := []string{
		"gpg.ssh.program",
		"gpg.format",
		"user.name",
		"user.email",
		"user.signingkey",
		"commit.gpgsign",
		"gpg.ssh.allowedsignersfile",
		"gpg.program",
		"include.path",
		"includeif.gitdir:/work/.path",
		"core.fsmonitor",
		"core.hookspath",
		"core.sshcommand",
		"filter.lfs.clean",
		"log.showsignature",
		"extensions.worktreeconfig",
		"remote.origin.promisor",
		"alias.log",
		"core",
		".url",
		"remote.origin.",
	}
	for _, configKey := range repoConfigRefusals {
		t.Run("repo config "+configKey+" is refused", func(t *testing.T) {
			res := cleanResults()
			res[key(argvConfig)] = &orchestration.ExecResult{Stdout: "core.bare\n" + configKey + "\nremote.origin.url\n"}
			r := &fakeProvenanceRunner{results: res}
			v, err := VerifyLaneProvenance(context.Background(), r, input())
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if v.Passed || v.Check != LaneProvenanceRepoConfig || !strings.Contains(v.Detail, configKey) {
				t.Fatalf("verdict = %+v, want repo_config naming %q", v, configKey)
			}
			if len(r.calls) != 1 {
				t.Fatalf("ran %q after refusing the config", r.calls)
			}
		})
	}

	t.Run("the keys a fresh clone writes pass", func(t *testing.T) {
		res := cleanResults()
		res[key(argvConfig)] = &orchestration.ExecResult{Stdout: "core.repositoryformatversion\ncore.filemode\n" +
			"core.bare\ncore.logallrefupdates\ncore.ignorecase\ncore.precomposeunicode\ncore.symlinks\n" +
			"extensions.objectformat\nremote.Origin.url\nremote.Origin.fetch\n" +
			"branch.row/1.fix.remote\nbranch.row/1.fix.merge\n\n"}
		v, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
		if err != nil || !v.Passed {
			t.Fatalf("verdict = %+v, err = %v; want pass", v, err)
		}
	})

	// A factory checkout writes the commit identity into the clone's config
	// (cloner.identify): each such key passes only with the expected fields
	// set and only when the clone holds exactly the one value expected.
	const (
		checkoutName  = "agent-api"
		checkoutEmail = "agent-api@example.test"
	)
	checkoutInput := func() LaneProvenanceInput {
		in := input()
		in.CheckoutAuthorName, in.CheckoutAuthorEmail, in.CheckoutSigningKey = checkoutName, checkoutEmail, trusted
		return in
	}
	checkoutValues := map[string]string{
		"user.name":                  checkoutName,
		"user.email":                 checkoutEmail,
		"gpg.format":                 "ssh",
		"user.signingkey":            "key::" + trusted,
		"commit.gpgsign":             "true",
		"gpg.ssh.allowedSignersFile": allowedSignersPath,
	}
	checkoutOrder := []string{"user.name", "user.email", "gpg.format", "user.signingkey", "commit.gpgsign", "gpg.ssh.allowedSignersFile"}
	argvGetAll := func(k string) []string { return pinned("config", "--local", "--null", "--get-all", k) }
	checkoutResults := func() map[string]*orchestration.ExecResult {
		res := cleanResults()
		res[key(argvConfig)] = &orchestration.ExecResult{Stdout: "core.repositoryformatversion\ncore.filemode\ncore.bare\ncore.logallrefupdates\n" +
			"remote.origin.url\nremote.origin.fetch\nuser.name\nuser.email\ngpg.format\nuser.signingkey\ncommit.gpgsign\n" +
			"gpg.ssh.allowedsignersfile\nbranch.issue/25-fix-the-thing.remote\nbranch.issue/25-fix-the-thing.merge\n"}
		for k, v := range checkoutValues {
			res[key(argvGetAll(k))] = &orchestration.ExecResult{Stdout: v + "\x00"}
		}
		return res
	}

	t.Run("the identity a factory checkout writes passes with each key read once", func(t *testing.T) {
		res := checkoutResults()
		res[key(argvConfig)].Stdout += "User.Name\n"
		r := &fakeProvenanceRunner{results: res}
		v, err := VerifyLaneProvenance(context.Background(), r, checkoutInput())
		if err != nil || !v.Passed {
			t.Fatalf("verdict = %+v, err = %v; want pass", v, err)
		}
		want := [][]string{argvConfig}
		for _, k := range checkoutOrder {
			want = append(want, argvGetAll(k))
		}
		want = append(want, argvShallow, argvHead, argvStatus, argvEmptyTree, argvTreeStat, argvIndex, argvCount, argvSig, argvBody)
		if !reflect.DeepEqual(r.calls, want) {
			t.Fatalf("calls = %q\nwant %q", r.calls, want)
		}
	})

	t.Run("the identity a factory checkout writes is refused without the expected fields", func(t *testing.T) {
		r := &fakeProvenanceRunner{results: checkoutResults()}
		v, err := VerifyLaneProvenance(context.Background(), r, input())
		if err != nil || v.Passed || v.Check != LaneProvenanceRepoConfig || !strings.Contains(v.Detail, "user.name") || len(r.calls) != 1 {
			t.Fatalf("verdict = %+v, err = %v, calls = %q; want repo_config on user.name with no further command", v, err, r.calls)
		}
	})

	checkoutRefusals := []struct {
		name, configKey string
		mutate          func(map[string]*orchestration.ExecResult)
	}{
		{"a different author email", "user.email", func(m map[string]*orchestration.ExecResult) {
			m[key(argvGetAll("user.email"))] = &orchestration.ExecResult{Stdout: "human@example.test\x00"}
		}},
		{"a different signing key", "user.signingkey", func(m map[string]*orchestration.ExecResult) {
			m[key(argvGetAll("user.signingkey"))] = &orchestration.ExecResult{Stdout: "key::ssh-ed25519 AAAAother\x00"}
		}},
		{"a second value for a key", "gpg.format", func(m map[string]*orchestration.ExecResult) {
			m[key(argvGetAll("gpg.format"))] = &orchestration.ExecResult{Stdout: "ssh\x00openpgp\x00"}
		}},
		{"a value with no NUL", "user.name", func(m map[string]*orchestration.ExecResult) {
			m[key(argvGetAll("user.name"))] = &orchestration.ExecResult{Stdout: checkoutName + "\n"}
		}},
		{"a listed key the expected name does not read", "commit.gpgsign", func(m map[string]*orchestration.ExecResult) {
			m[key(argvGetAll("commit.gpgsign"))] = &orchestration.ExecResult{ExitCode: 1}
		}},
		{"gpg.program beside the identity", "gpg.program", func(m map[string]*orchestration.ExecResult) {
			m[key(argvConfig)].Stdout += "gpg.program\n"
		}},
		{"gpg.ssh.program beside the identity", "gpg.ssh.program", func(m map[string]*orchestration.ExecResult) {
			m[key(argvConfig)].Stdout += "gpg.ssh.program\n"
		}},
		{"core.hookspath beside the identity", "core.hookspath", func(m map[string]*orchestration.ExecResult) {
			m[key(argvConfig)].Stdout += "core.hookspath\n"
		}},
	}
	for _, tc := range checkoutRefusals {
		t.Run("checkout identity: "+tc.name+" is refused", func(t *testing.T) {
			res := checkoutResults()
			tc.mutate(res)
			r := &fakeProvenanceRunner{results: res}
			v, err := VerifyLaneProvenance(context.Background(), r, checkoutInput())
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if v.Passed || v.Check != LaneProvenanceRepoConfig || !strings.Contains(v.Detail, tc.configKey) {
				t.Fatalf("verdict = %+v, want repo_config naming %q", v, tc.configKey)
			}
			for _, secret := range []string{"human@example.test", "AAAAother", "openpgp"} {
				if strings.Contains(v.Detail, secret) {
					t.Fatalf("detail %q prints a value", v.Detail)
				}
			}
			for _, c := range r.calls {
				if key(c) == key(argvShallow) {
					t.Fatalf("ran %q after refusing the config", r.calls)
				}
			}
		})
	}

	t.Run("a config that cannot be read is an error", func(t *testing.T) {
		res := cleanResults()
		res[key(argvConfig)] = &orchestration.ExecResult{ExitCode: 1, Stderr: "fatal: not in a git directory"}
		r := &fakeProvenanceRunner{results: res}
		v, err := VerifyLaneProvenance(context.Background(), r, input())
		var pe *LaneProvenanceError
		if !errors.As(err, &pe) || v.Passed || len(r.calls) != 1 {
			t.Fatalf("verdict = %+v, err = %v, calls = %d; want a LaneProvenanceError and no further command", v, err, len(r.calls))
		}
	})

	t.Run("a flagged entry's detail names its path and flag", func(t *testing.T) {
		res := cleanResults()
		res[key(argvIndex)] = &orchestration.ExecResult{Stdout: "h pkg/x_test.go\nX 0 2\n"}
		v, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
		if err != nil || v.Passed || v.Detail != "pkg/x_test.go is flagged assume-unchanged in the index" {
			t.Fatalf("verdict = %+v, err = %v", v, err)
		}
	})

	t.Run("a tip with no file passes on an empty index", func(t *testing.T) {
		res := cleanResults()
		res[key(argvTreeStat)] = &orchestration.ExecResult{Stdout: ""}
		res[key(argvIndex)] = &orchestration.ExecResult{Stdout: "X 0 0\n"}
		v, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
		if err != nil || !v.Passed {
			t.Fatalf("verdict = %+v, err = %v; want pass", v, err)
		}
	})

	t.Run("dirty detail is the first line", func(t *testing.T) {
		res := cleanResults()
		res[key(argvStatus)] = &orchestration.ExecResult{Stdout: "\n M a.go\n?? b.txt\n"}
		v, _ := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
		if !strings.Contains(v.Detail, "M a.go") || strings.Contains(v.Detail, "b.txt") {
			t.Fatalf("detail = %q", v.Detail)
		}
	})

	errorCases := []struct {
		name   string
		mutate func(map[string]*orchestration.ExecResult)
	}{
		{"fewer signature records than counted", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(c2, "G", agent, trustedFP) + "\n"}
		}},
		{"fewer body records than counted", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: c2 + "\x1ffeat: two\n\x00"}
		}},
		{"a body record with no SHA is malformed, not skipped", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: tip + "\x1ffeat: one\n\x00" +
				"Co-Authored-By: Claude <noreply@example.test>\n\x00" + c2 + "\x1ffeat: two\n\x00"}
		}},
		{"an index listing shorter than the tip's files", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "X 0 1\n"}
		}},
		{"an index listing longer than the tip's files", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "X 0 3\n"}
		}},
		{"an index answer with no X line", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: ""}
		}},
		{"an index listing that exited non-zero", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "X 128 2\n"}
		}},
		{"an index record that does not parse", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "go.mod\nX 0 2\n"}
		}},
		{"an index entry with another tag", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "M pkg/x.go\nX 0 2\n"}
		}},
		{"a plain cached entry in the index answer", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "H go.mod\nX 0 2\n"}
		}},
		{"an X line with no count", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "X 0\n"}
		}},
		{"an X line whose count does not parse", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "X 0 two\n"}
		}},
		{"an X line after a blank line", func(m map[string]*orchestration.ExecResult) {
			m[key(argvIndex)] = &orchestration.ExecResult{Stdout: "\nX 0 2\n"}
		}},
		{"a file count that does not parse", func(m map[string]*orchestration.ExecResult) {
			m[key(argvTreeStat)] = &orchestration.ExecResult{Stdout: " 2 Dateien geändert\n"}
		}},
		{"an empty tree that is not an object name", func(m map[string]*orchestration.ExecResult) {
			m[key(argvEmptyTree)] = &orchestration.ExecResult{Stdout: "--output=/tmp/x\n"}
		}},
		{"count not an integer", func(m map[string]*orchestration.ExecResult) {
			m[key(argvCount)] = &orchestration.ExecResult{Stdout: "two\n"}
		}},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			res := cleanResults()
			tc.mutate(res)
			v, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
			var pe *LaneProvenanceError
			if err == nil || v.Passed || !errors.As(err, &pe) {
				t.Fatalf("verdict = %+v, err = %v; want a LaneProvenanceError", v, err)
			}
		})
	}

	t.Run("exit 128 is a LaneProvenanceError with stderr redacted", func(t *testing.T) {
		// Split so a secret scanner does not flag the fixture; the value is still JWT-shaped.
		const secret = "eyJ" + "hbGciOiJIUzI1NiJ9" + "." + "eyJ" + "zdWIiOiJsYW5lIn0" + "." + "c2lnbmF0dXJlLXZhbHVl"
		res := cleanResults()
		res[key(argvCount)] = &orchestration.ExecResult{ExitCode: 128,
			Stderr: "fatal: bad revision, token " + secret + "\n"}
		_, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
		var pe *LaneProvenanceError
		if !errors.As(err, &pe) {
			t.Fatalf("err = %v, want *LaneProvenanceError", err)
		}
		if pe.ExitCode != 128 || pe.Command != key(argvCount) {
			t.Fatalf("error = %+v", pe)
		}
		if strings.Contains(pe.Stderr, secret) || strings.Contains(err.Error(), secret) {
			t.Fatalf("stderr not redacted: %q", pe.Stderr)
		}
	})

	t.Run("an Exec error is wrapped", func(t *testing.T) {
		boom := errors.New("container gone")
		r := &fakeProvenanceRunner{results: cleanResults(), errs: map[string]error{key(argvStatus): boom}}
		_, err := VerifyLaneProvenance(context.Background(), r, input())
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped %v", err, boom)
		}
	})

	t.Run("a nil result is an error", func(t *testing.T) {
		res := cleanResults()
		res[key(argvHead)] = nil
		_, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
		if err == nil {
			t.Fatal("want an error for a nil result")
		}
	})

	badInputs := []struct {
		name   string
		mutate func(*LaneProvenanceInput)
	}{
		{"bad tip", func(in *LaneProvenanceInput) { in.TipSHA = "abc123" }},
		{"bad base", func(in *LaneProvenanceInput) { in.BaseRef = "--upload-pack=x" }},
		{"blank base", func(in *LaneProvenanceInput) { in.BaseRef = "" }},
		{"blank path", func(in *LaneProvenanceInput) { in.AllowedSignersPath = "" }},
		{"relative path", func(in *LaneProvenanceInput) { in.AllowedSignersPath = "lane/allowed_signers" }},
		{"dash path", func(in *LaneProvenanceInput) { in.AllowedSignersPath = "-" }},
		{"blank ssh-keygen path", func(in *LaneProvenanceInput) { in.SSHKeygenPath = "" }},
		{"relative ssh-keygen path", func(in *LaneProvenanceInput) { in.SSHKeygenPath = "ssh-keygen" }},
		{"ssh-keygen path with a line break", func(in *LaneProvenanceInput) { in.SSHKeygenPath = "/usr/bin/ssh-keygen\n" }},
		{"no parsable key", func(in *LaneProvenanceInput) { in.TrustedSignerKeys = []string{"not a key", ""} }},
		{"no keys", func(in *LaneProvenanceInput) { in.TrustedSignerKeys = nil }},
		{"blank agent email", func(in *LaneProvenanceInput) { in.AgentEmail = "  " }},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			in := input()
			tc.mutate(&in)
			r := &fakeProvenanceRunner{results: cleanResults()}
			v, err := VerifyLaneProvenance(context.Background(), r, in)
			if err == nil || v.Passed {
				t.Fatalf("verdict = %+v, err = nil; want refused", v)
			}
			if len(r.calls) != 0 {
				t.Fatalf("ran %q before refusing the input", r.calls)
			}
		})
	}

	t.Run("nil runner is refused", func(t *testing.T) {
		if _, err := VerifyLaneProvenance(context.Background(), nil, input()); err == nil {
			t.Fatal("want an error for a nil runner")
		}
	})
}

// TestLaneShortstatFiles reads the file count of a --shortstat line and
// refuses anything else.
func TestLaneShortstatFiles(t *testing.T) {
	for in, want := range map[string]int{
		"":                                   0,
		" 1 file changed, 3 insertions(+)\n": 1,
		" 1 file changed\n":                  1,
		" 4021 files changed, 99 insertions(+), 2 deletions(-)\n": 4021,
	} {
		if got, ok := laneShortstatFiles(in); !ok || got != want {
			t.Fatalf("laneShortstatFiles(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"x files changed", " 2 Dateien geändert", "0 files changed", "-1 files changed", "3 files"} {
		if _, ok := laneShortstatFiles(in); ok {
			t.Fatalf("laneShortstatFiles(%q) parsed, want refused", in)
		}
	}
}
