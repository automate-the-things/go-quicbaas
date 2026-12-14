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
	// refs, grafts, hooks and fsmonitor of the clone are all pinned off.
	pinned := func(args ...string) []string {
		return append([]string{"env", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=/dev/null",
			"git", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)
	}
	argvConfig := pinned("config", "--local", "--name-only", "--list")
	argvShallow := pinned("rev-parse", "--is-shallow-repository")
	argvHead := pinned("rev-parse", "HEAD")
	argvStatus := pinned("status", "--porcelain=v1", "--untracked-files=all")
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
			key(argvConfig):  {Stdout: "core.repositoryformatversion\ncore.filemode\ncore.bare\ncore.logallrefupdates\nremote.origin.url\nremote.origin.fetch\nbranch.main.remote\nbranch.main.merge\n"},
			key(argvShallow): {Stdout: "false\n"},
			key(argvHead):    {Stdout: strings.ToUpper(tip) + "\n"},
			key(argvStatus):  {Stdout: ""},
			key(argvCount):   {Stdout: "2\n"},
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

	t.Run("clean tip passes with the seven argv exact", func(t *testing.T) {
		r := &fakeProvenanceRunner{results: cleanResults()}
		v, err := VerifyLaneProvenance(context.Background(), r, input())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !v.Passed || v.Check != "" {
			t.Fatalf("verdict = %+v, want pass", v)
		}
		want := [][]string{argvConfig, argvShallow, argvHead, argvStatus, argvCount, argvSig, argvBody}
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
		{"zero commits", func(m map[string]*orchestration.ExecResult) {
			m[key(argvCount)] = &orchestration.ExecResult{Stdout: "0\n"}
		}, LaneProvenanceEmptyRange, "", 5},
		{"signature not good", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "G", agent, trustedFP) + "\n" +
				sigLine(c2, "U", agent, trustedFP) + "\n"}
		}, LaneProvenanceSignature, c2, 6},
		{"unsigned", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "N", agent, "") + "\n" +
				sigLine(c2, "G", agent, trustedFP) + "\n"}
		}, LaneProvenanceSignature, tip, 6},
		{"signer key not trusted", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "G", agent, trustedFP) + "\n" +
				sigLine(c2, "G", agent, otherFP) + "\n"}
		}, LaneProvenanceSignature, c2, 6},
		{"author not the agent", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "G", "human@example.test", trustedFP) + "\n" +
				sigLine(c2, "G", agent, trustedFP) + "\n"}
		}, LaneProvenanceAuthor, tip, 6},
		{"signature checked before author", func(m map[string]*orchestration.ExecResult) {
			m[key(argvSig)] = &orchestration.ExecResult{Stdout: sigLine(tip, "B", "human@example.test", trustedFP) + "\n" +
				sigLine(c2, "G", agent, trustedFP) + "\n"}
		}, LaneProvenanceSignature, tip, 6},
		{"co-author naming Claude", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: tip + "\x1ffeat: one\n\x00" +
				c2 + "\x1ffeat: two\n\nCo-Authored-By: Claude <noreply@example.test>\n\x00"}
		}, LaneProvenanceAttributionTrailer, c2, 7},
		{"generated-with footer", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: tip +
				"\x1ffeat: one\n\nGenerated with Claude Code\n\x00" + c2 + "\x1ffeat: two\n\x00"}
		}, LaneProvenanceAttributionTrailer, tip, 7},
		{"a record separator in the message hides no trailer", func(m map[string]*orchestration.ExecResult) {
			m[key(argvBody)] = &orchestration.ExecResult{Stdout: tip +
				"\x1ffeat: one\n\x1e\nCo-Authored-By: Claude <noreply@example.test>\n\x00" + c2 + "\x1ffeat: two\n\x00"}
		}, LaneProvenanceAttributionTrailer, tip, 7},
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
		{"count not an integer", func(m map[string]*orchestration.ExecResult) {
			m[key(argvCount)] = &orchestration.ExecResult{Stdout: "two\n"}
		}},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			res := cleanResults()
			tc.mutate(res)
			v, err := VerifyLaneProvenance(context.Background(), &fakeProvenanceRunner{results: res}, input())
			if err == nil || v.Passed {
				t.Fatalf("verdict = %+v, err = nil; want an error", v)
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
