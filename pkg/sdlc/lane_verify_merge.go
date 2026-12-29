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
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// LaneCommandRunner runs one argv in a lane's job container. A non-zero exit
// is reported in the result, not as an error; the error is for a command that
// could not be run at all.
type LaneCommandRunner interface {
	Exec(ctx context.Context, cmd []string) (*container.ExecResult, error)
}

var _ LaneCommandRunner = (*orchestration.JobContainer)(nil)

// LaneMergeTreeVerdict is the outcome of merging a lane tip onto its base
// without touching any working tree (SF-VG-03).
type LaneMergeTreeVerdict struct {
	// Clean is true when the tip merges onto the base with no conflict.
	Clean bool
	// Tree is the OID of the merged tree git wrote (with conflict markers
	// in it when Clean is false).
	Tree string
	// Conflicts lists the conflicting paths in git's order; empty when Clean.
	Conflicts []string
}

// LaneMergeTreeError reports a git merge-tree run that neither merged cleanly
// nor reported a conflict: a bad ref, a git too old for --write-tree, a
// broken repository. Stderr is already redacted.
type LaneMergeTreeError struct {
	ExitCode int
	Stderr   string
}

func (e *LaneMergeTreeError) Error() string {
	msg := fmt.Sprintf("sdlc: lane merge-tree failed with exit code %d", e.ExitCode)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

// laneMergeTreeStderrMax caps the stderr carried in a LaneMergeTreeError.
const laneMergeTreeStderrMax = 2048

// VerifyLaneMergeTree runs `git merge-tree --write-tree` of tipSHA on baseRef
// through runner (the lane's job container) and reports whether the merge is
// clean or which paths conflict. tipSHA must be a full 40- or 64-character
// hex object name; baseRef must be non-blank and must not look like an
// option. Refused input never reaches the runner. It needs git 2.38 or later
// in the container.
func VerifyLaneMergeTree(ctx context.Context, runner LaneCommandRunner, baseRef, tipSHA string) (LaneMergeTreeVerdict, error) {
	if runner == nil {
		return LaneMergeTreeVerdict{}, errors.New("sdlc: lane merge-tree: no command runner")
	}
	if err := validLaneBaseRef(baseRef); err != nil {
		return LaneMergeTreeVerdict{}, err
	}
	if !isFullHexSHA(tipSHA) {
		return LaneMergeTreeVerdict{}, fmt.Errorf("sdlc: lane merge-tree: tip %q is not a full hex commit SHA", redactSecrets(tipSHA))
	}

	// Pinned as the provenance check is: no replace ref, graft, hook or
	// fsmonitor the clone names changes the trees merged.
	argv := laneProvenanceGit("merge-tree", "--write-tree", "--name-only", "--no-messages", baseRef, tipSHA)
	res, err := runner.Exec(ctx, argv)
	if err != nil {
		return LaneMergeTreeVerdict{}, fmt.Errorf("sdlc: lane merge-tree: %w", err)
	}
	if res == nil {
		return LaneMergeTreeVerdict{}, errors.New("sdlc: lane merge-tree: runner returned no result")
	}

	switch res.ExitCode {
	case 0, 1:
		tree, paths := parseMergeTreeOutput(res.Stdout)
		if !isFullHexSHA(tree) {
			return LaneMergeTreeVerdict{}, &LaneMergeTreeError{
				ExitCode: res.ExitCode,
				Stderr:   "unexpected output: no tree OID",
			}
		}
		if res.ExitCode == 0 {
			return LaneMergeTreeVerdict{Clean: true, Tree: tree}, nil
		}
		return LaneMergeTreeVerdict{Clean: false, Tree: tree, Conflicts: paths}, nil
	default:
		return LaneMergeTreeVerdict{}, &LaneMergeTreeError{
			ExitCode: res.ExitCode,
			Stderr:   truncateLaneStderr(redactSecrets(strings.TrimSpace(res.Stderr))),
		}
	}
}

// parseMergeTreeOutput splits merge-tree --name-only output into the tree OID
// (line 1) and the conflicting paths (the remaining non-blank lines).
func parseMergeTreeOutput(stdout string) (string, []string) {
	lines := strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n")
	tree := strings.TrimSpace(lines[0])
	var paths []string
	for _, l := range lines[1:] {
		if strings.TrimSpace(l) == "" {
			continue
		}
		paths = append(paths, l)
	}
	return tree, paths
}

func validLaneBaseRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	switch {
	case trimmed == "":
		return errors.New("sdlc: lane merge-tree: blank base ref")
	case trimmed != ref || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\r\n\x00"):
		return fmt.Errorf("sdlc: lane merge-tree: base ref %q refused", redactSecrets(ref))
	}
	return nil
}

// isFullHexSHA reports whether s is a full SHA-1 (40) or SHA-256 (64) hex
// object name.
func isFullHexSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func truncateLaneStderr(s string) string {
	if len(s) <= laneMergeTreeStderrMax {
		return s
	}
	return s[:laneMergeTreeStderrMax] + "…"
}
