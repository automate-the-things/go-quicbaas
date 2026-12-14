// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// LaneProvenanceInput is what VerifyLaneProvenance checks a lane tip
// against (SF-VG-02). The caller fetches the keys the forge publishes for the
// agent and writes them to an allowed_signers file inside the lane's job
// container; this check only reads that file through git.
type LaneProvenanceInput struct {
	// BaseRef is the ref the lane branched from; the range checked is
	// BaseRef..TipSHA.
	BaseRef string
	// TipSHA is the full hex SHA of the lane tip the clone must be at.
	TipSHA string
	// AllowedSignersPath is the absolute container path of the
	// allowed_signers file holding TrustedSignerKeys.
	AllowedSignersPath string
	// SSHKeygenPath is the absolute container path of the ssh-keygen the
	// image ships. Signatures are verified by it, named on the command
	// line, never by a program the clone's config names.
	SSHKeygenPath string
	// AgentEmail is the agent identity every commit must be authored by.
	AgentEmail string
	// TrustedSignerKeys are authorized_keys lines; a commit signature must
	// be by one of them.
	TrustedSignerKeys []string
}

// LaneProvenanceCheck names the SF-VG-02 check a verdict refused on.
type LaneProvenanceCheck string

const (
	// LaneProvenanceRepoConfig: the clone's own git config sets a key a
	// fresh clone does not, so it could change what git runs or reports.
	LaneProvenanceRepoConfig LaneProvenanceCheck = "repo_config"
	// LaneProvenanceCleanClone: the clone is not at the tip, or has
	// modified or untracked files.
	LaneProvenanceCleanClone LaneProvenanceCheck = "clean_clone"
	// LaneProvenanceShallowClone: the clone is shallow, so its shallow file
	// can hide commits of the range from every later check.
	LaneProvenanceShallowClone LaneProvenanceCheck = "shallow_clone"
	// LaneProvenanceEmptyRange: base..tip holds no commit.
	LaneProvenanceEmptyRange LaneProvenanceCheck = "empty_range"
	// LaneProvenanceSignature: a commit is not signed good by a trusted key.
	LaneProvenanceSignature LaneProvenanceCheck = "signature"
	// LaneProvenanceAuthor: a commit's author is not the agent identity.
	LaneProvenanceAuthor LaneProvenanceCheck = "author"
	// LaneProvenanceAttributionTrailer: a commit message credits an AI tool.
	LaneProvenanceAttributionTrailer LaneProvenanceCheck = "attribution_trailer"
)

// LaneProvenanceVerdict is a pass, or the first refusing check with the
// commit it refused (blank for the clone and range checks).
type LaneProvenanceVerdict struct {
	Passed bool
	Check  LaneProvenanceCheck
	Commit string
	Detail string
}

// LaneProvenanceError is a git command in the container that exited non-zero
// or answered in a shape the check cannot read. Stderr is redacted and
// truncated.
type LaneProvenanceError struct {
	Command  string
	ExitCode int
	Stderr   string
}

func (e *LaneProvenanceError) Error() string {
	msg := fmt.Sprintf("sdlc: lane provenance: %s exited %d", e.Command, e.ExitCode)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

// laneProvenanceGit is the argv of a git command the check runs: hooks and
// fsmonitor are pinned off on the command line, which outranks any config
// file, so no program the clone names runs.
//
// History is pinned to the objects themselves. --no-replace-objects stops a
// refs/replace/<sha> the lane wrote from standing in for a commit, which
// would let a log print the replacement's signature, author and message
// beside the real commit's SHA; GIT_GRAFT_FILE=/dev/null stops an
// info/grafts file from rewriting a commit's parents and so hiding commits
// from the range. A shallow clone, whose shallow file does the same, is
// refused by the check itself.
func laneProvenanceGit(args ...string) []string {
	return append([]string{"env", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=/dev/null",
		"git", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)
}

// laneCloneConfigKeys are the keys a fresh clone writes to its own config
// without subsection; any other repository-local key is refused.
var laneCloneConfigKeys = map[string]bool{
	"core.repositoryformatversion": true,
	"core.filemode":                true,
	"core.bare":                    true,
	"core.logallrefupdates":        true,
	"core.ignorecase":              true,
	"core.precomposeunicode":       true,
	"core.symlinks":                true,
	"extensions.objectformat":      true,
}

// laneCloneConfigAllowed reports whether a repository-local key, as
// `git config --name-only --list` prints it, is one a fresh clone writes:
// the core keys above, a remote's url and fetch, and a branch's remote and
// merge. An include, a gpg, filter, diff or alias key, or a worktree config
// extension, is not.
func laneCloneConfigAllowed(key string) bool {
	key = strings.TrimSpace(key)
	first, last := strings.Index(key, "."), strings.LastIndex(key, ".")
	if first <= 0 || last == len(key)-1 {
		return false
	}
	if first == last {
		return laneCloneConfigKeys[strings.ToLower(key)]
	}
	section, variable := strings.ToLower(key[:first]), strings.ToLower(key[last+1:])
	switch section {
	case "remote":
		return variable == "url" || variable == "fetch"
	case "branch":
		return variable == "remote" || variable == "merge"
	}
	return false
}

// laneProvenanceSigFormat prints one line per commit: SHA, signature status,
// author email and signing key fingerprint.
const laneProvenanceSigFormat = "--format=%H%x1f%G?%x1f%ae%x1f%GF"

// laneProvenanceBodyFormat is read with -z: git ends each commit's record
// with a NUL, which no commit message can carry, so no message can move a
// line of itself out of the record the trailer check reads. Each record is
// the full SHA, a unit separator and the raw message.
const laneProvenanceBodyFormat = "--format=%H%x1f%B"

// VerifyLaneProvenance runs SF-VG-02 in the lane's job container: the clone
// must be clean at the tip, and every commit of base..tip must be signed good
// by a trusted key, authored by the agent identity and free of AI-attribution
// trailers. It returns a pass or the first refusing check; an error means the
// check could not be run.
func VerifyLaneProvenance(ctx context.Context, runner LaneCommandRunner, in LaneProvenanceInput) (LaneProvenanceVerdict, error) {
	if runner == nil {
		return LaneProvenanceVerdict{}, errors.New("sdlc: lane provenance: no command runner")
	}
	if err := validLaneBaseRef(in.BaseRef); err != nil {
		return LaneProvenanceVerdict{}, err
	}
	if !isFullHexSHA(in.TipSHA) {
		return LaneProvenanceVerdict{}, fmt.Errorf("sdlc: lane provenance: tip %q is not a full hex commit SHA", redactSecrets(in.TipSHA))
	}
	if err := laneContainerPath("allowed signers", in.AllowedSignersPath); err != nil {
		return LaneProvenanceVerdict{}, err
	}
	if err := laneContainerPath("ssh-keygen", in.SSHKeygenPath); err != nil {
		return LaneProvenanceVerdict{}, err
	}
	agent := strings.ToLower(strings.TrimSpace(in.AgentEmail))
	if agent == "" {
		return LaneProvenanceVerdict{}, errors.New("sdlc: lane provenance: blank agent email")
	}
	trusted := map[string]bool{}
	for _, k := range in.TrustedSignerKeys {
		if fp, err := sshKeyFingerprint(k); err == nil {
			trusted[fp] = true
		}
	}
	if len(trusted) == 0 {
		return LaneProvenanceVerdict{}, errors.New("sdlc: lane provenance: no parsable trusted signer key")
	}
	rangeSpec := in.BaseRef + ".." + in.TipSHA

	// The clone's own config could name the program that verifies a
	// signature, rewrite what a log prints or include another file: refuse
	// every key a fresh clone does not write before git reads anything else.
	config, err := runLaneProvenance(ctx, runner, laneProvenanceGit("config", "--local", "--name-only", "--list"))
	if err != nil {
		return LaneProvenanceVerdict{}, err
	}
	for _, line := range strings.Split(config, "\n") {
		key := strings.TrimSpace(line)
		if key != "" && !laneCloneConfigAllowed(key) {
			return LaneProvenanceVerdict{Check: LaneProvenanceRepoConfig,
				Detail: "the clone's config sets " + truncateLaneStderr(redactSecrets(key))}, nil
		}
	}

	// A shallow file cuts a commit's parents as a graft does: refuse it, so
	// no commit of the range is hidden from the count and the log.
	shallow, err := runLaneProvenance(ctx, runner, laneProvenanceGit("rev-parse", "--is-shallow-repository"))
	if err != nil {
		return LaneProvenanceVerdict{}, err
	}
	if got := strings.TrimSpace(shallow); got != "false" {
		return LaneProvenanceVerdict{Check: LaneProvenanceShallowClone,
			Detail: "the clone is shallow (" + truncateLaneStderr(redactSecrets(got)) + ")"}, nil
	}

	// SF-VG-02 clean clone: the checkout is the tip itself.
	head, err := runLaneProvenance(ctx, runner, laneProvenanceGit("rev-parse", "HEAD"))
	if err != nil {
		return LaneProvenanceVerdict{}, err
	}
	if got := strings.TrimSpace(head); !strings.EqualFold(got, in.TipSHA) {
		return LaneProvenanceVerdict{Check: LaneProvenanceCleanClone,
			Detail: "HEAD is " + truncateLaneStderr(redactSecrets(got)) + ", not the lane tip"}, nil
	}

	// SF-VG-02 clean clone: nothing modified, staged or untracked.
	status, err := runLaneProvenance(ctx, runner, laneProvenanceGit("status", "--porcelain=v1", "--untracked-files=all"))
	if err != nil {
		return LaneProvenanceVerdict{}, err
	}
	for _, line := range strings.Split(status, "\n") {
		if strings.TrimSpace(line) != "" {
			return LaneProvenanceVerdict{Check: LaneProvenanceCleanClone,
				Detail: truncateLaneStderr(redactSecrets(strings.TrimRight(line, "\r")))}, nil
		}
	}

	// The exec layer keeps only the tail of a long stdout: count the commits
	// first, and refuse to judge a log that carries fewer complete records.
	countCmd := laneProvenanceGit("rev-list", "--count", rangeSpec)
	counted, err := runLaneProvenance(ctx, runner, countCmd)
	if err != nil {
		return LaneProvenanceVerdict{}, err
	}
	want, convErr := strconv.Atoi(strings.TrimSpace(counted))
	if convErr != nil || want < 0 {
		return LaneProvenanceVerdict{}, &LaneProvenanceError{Command: strings.Join(countCmd, " "),
			Stderr: "unexpected output: the commit count did not parse"}
	}
	if want == 0 {
		return LaneProvenanceVerdict{Check: LaneProvenanceEmptyRange,
			Detail: "no commit between the base and the lane tip"}, nil
	}

	// SF-VG-02 signature, then author, per commit.
	// The verifier is pinned: ssh signatures, checked by the image's
	// ssh-keygen against the trusted allowed_signers file.
	sigCmd := laneProvenanceGit("-c", "gpg.format=ssh", "-c", "gpg.ssh.program="+in.SSHKeygenPath,
		"-c", "gpg.ssh.allowedSignersFile="+in.AllowedSignersPath, "log", laneProvenanceSigFormat, rangeSpec)
	sigOut, err := runLaneProvenance(ctx, runner, sigCmd)
	if err != nil {
		return LaneProvenanceVerdict{}, err
	}
	var sigRecords [][]string
	for _, line := range strings.Split(sigOut, "\n") {
		fields := strings.Split(strings.TrimRight(line, "\r"), "\x1f")
		if len(fields) == 4 && isFullHexSHA(strings.TrimSpace(fields[0])) {
			sigRecords = append(sigRecords, fields)
		}
	}
	if len(sigRecords) != want {
		return LaneProvenanceVerdict{}, &LaneProvenanceError{Command: strings.Join(sigCmd, " "),
			Stderr: "log incomplete: " + strconv.Itoa(len(sigRecords)) + " of " + strconv.Itoa(want) + " commits read"}
	}
	for _, f := range sigRecords {
		sha, status, email, fp := strings.TrimSpace(f[0]), strings.TrimSpace(f[1]), strings.TrimSpace(f[2]), strings.TrimSpace(f[3])
		if status != "G" {
			return LaneProvenanceVerdict{Check: LaneProvenanceSignature, Commit: sha,
				Detail: "signature status " + strconv.Quote(status) + ", want G"}, nil
		}
		if !trusted[fp] {
			return LaneProvenanceVerdict{Check: LaneProvenanceSignature, Commit: sha,
				Detail: "signed by " + truncateLaneStderr(redactSecrets(fp)) + ", not a trusted key"}, nil
		}
		if !strings.EqualFold(email, agent) {
			return LaneProvenanceVerdict{Check: LaneProvenanceAuthor, Commit: sha,
				Detail: "author " + truncateLaneStderr(redactSecrets(email)) + " is not the agent identity"}, nil
		}
	}

	// SF-VG-02 no tool-attribution trailers: the publisher's own rule, with
	// the footer pattern never tested against the subject line.
	bodyCmd := laneProvenanceGit("log", "-z", laneProvenanceBodyFormat, rangeSpec)
	bodyOut, err := runLaneProvenance(ctx, runner, bodyCmd)
	if err != nil {
		return LaneProvenanceVerdict{}, err
	}
	records, malformed := splitLaneCommitBodies(bodyOut)
	if malformed || len(records) != want {
		return LaneProvenanceVerdict{}, &LaneProvenanceError{Command: strings.Join(bodyCmd, " "),
			Stderr: "log incomplete: " + strconv.Itoa(len(records)) + " of " + strconv.Itoa(want) + " commits read"}
	}
	for _, record := range records {
		sha, body := record[0], record[1]
		for i, line := range strings.Split(body, "\n") {
			if isToolCoAuthor(line) || (i > 0 && generatedFooter.MatchString(line)) {
				return LaneProvenanceVerdict{Check: LaneProvenanceAttributionTrailer, Commit: sha,
					Detail: truncateLaneStderr(redactSecrets(strings.TrimSpace(line)))}, nil
			}
		}
	}
	return LaneProvenanceVerdict{Passed: true}, nil
}

// laneContainerPath refuses a container path that is not absolute or that
// carries surrounding space or a line break.
func laneContainerPath(name, p string) error {
	if !path.IsAbs(p) || strings.TrimSpace(p) != p || strings.ContainsAny(p, "\r\n\x00") {
		return fmt.Errorf("sdlc: lane provenance: %s path %q is not an absolute path", name, redactSecrets(p))
	}
	return nil
}

// splitLaneCommitBodies splits `git log -z` output into (SHA, message)
// pairs. Every record must open with a full SHA and a unit separator; one
// that does not makes the whole read malformed, never a record to skip.
func splitLaneCommitBodies(out string) (records [][2]string, malformed bool) {
	for _, record := range strings.Split(out, "\x00") {
		if strings.TrimSpace(record) == "" {
			continue
		}
		sha, body, found := strings.Cut(record, "\x1f")
		sha = strings.TrimSpace(sha)
		if !found || !isFullHexSHA(sha) {
			return records, true
		}
		records = append(records, [2]string{sha, body})
	}
	return records, false
}

// runLaneProvenance runs one argv and returns its stdout; an Exec error is
// wrapped and a non-zero exit is a *LaneProvenanceError.
func runLaneProvenance(ctx context.Context, runner LaneCommandRunner, argv []string) (string, error) {
	cmd := strings.Join(argv, " ")
	res, err := runner.Exec(ctx, argv)
	if err != nil {
		return "", fmt.Errorf("sdlc: lane provenance: %s: %w", cmd, err)
	}
	if res == nil {
		return "", fmt.Errorf("sdlc: lane provenance: %s: runner returned no result", cmd)
	}
	if res.ExitCode != 0 {
		return "", &LaneProvenanceError{Command: cmd, ExitCode: res.ExitCode,
			Stderr: truncateLaneStderr(redactSecrets(strings.TrimSpace(res.Stderr)))}
	}
	return res.Stdout, nil
}
