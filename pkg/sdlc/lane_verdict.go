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
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// LaneVerifyGate names one of the lane-verify gates (SF-VG-04, plan #2361
// seam 2).
type LaneVerifyGate string

const (
	// LaneGateProvenance is SF-VG-02: a clean clone and every commit of the
	// lane signed by a trusted key, authored by the agent, with no
	// tool-attribution trailer.
	LaneGateProvenance LaneVerifyGate = "provenance"
	// LaneGateMergeTree is SF-VG-03: the tip merges into main with no
	// conflict.
	LaneGateMergeTree LaneVerifyGate = "merge_tree"
	// LaneGateProjectVerify is one of the project's verify commands, run
	// through the job's Verify seam.
	LaneGateProjectVerify LaneVerifyGate = "project_verify"
)

// laneCheckNoCommands is the project_verify refusal for a project with no
// verify command: a lane with nothing to run is not verified (fails closed).
const laneCheckNoCommands = "no_commands"

// laneCheckConflict is the merge_tree refusal for a conflicting merge.
const laneCheckConflict = "conflict"

// LaneGateLog is the log one gate that ran keeps (SF-D-20). Name is the
// command for a project_verify gate and the gate name otherwise.
type LaneGateLog struct {
	Gate     LaneVerifyGate `json:"gate"`
	Name     string         `json:"name"`
	Passed   bool           `json:"passed"`
	ExitCode int            `json:"exit_code,omitempty"`
	Log      string         `json:"log,omitempty"`
}

// LaneVerdict is the outcome of the lane's gates on one committed tip
// (SF-VG-04, SF-D-20): the record a later lane stores on the writer's
// attempt and the train reads. A refusal names the gate, the check that
// said no, the commit it concerns (provenance only) and a redacted detail.
type LaneVerdict struct {
	Passed bool `json:"passed"`
	// MainSHA is the main commit the merge was judged onto: every pass and
	// every refusal carries it, so the record says which main it holds for.
	MainSHA string         `json:"main_sha,omitempty"`
	Gate    LaneVerifyGate `json:"gate,omitempty"`
	Check   string         `json:"check,omitempty"`
	Commit  string         `json:"commit,omitempty"`
	Detail  string         `json:"detail,omitempty"`
	Gates   []LaneGateLog  `json:"gates,omitempty"`
}

// LaneVerifyInput is what the gates run over. Provenance covers
// LaneBaseRef..TipSHA; merge-tree puts TipSHA onto MainSHA; Commands are the
// project's verify commands (blank ones are dropped).
type LaneVerifyInput struct {
	TipSHA      string
	LaneBaseRef string
	// MainSHA is the commit main is at on the forge, as publisher.FetchBase
	// answers it, never a ref of the lane's clone: a ref there can be older
	// than main, and the worker can move it.
	MainSHA            string
	AllowedSignersPath string
	SSHKeygenPath      string
	AgentEmail         string
	TrustedSignerKeys  []string
	// CheckoutAuthorName, CheckoutAuthorEmail and CheckoutSigningKey are the
	// identity the factory's checkout wrote into the clone's config; see
	// LaneProvenanceInput.
	CheckoutAuthorName  string
	CheckoutAuthorEmail string
	CheckoutSigningKey  string
	Commands            []string
}

// LaneGateVerifier is the seam every runner verifies through.
type LaneGateVerifier interface {
	Verify(ctx context.Context, criteria []orchestration.ReviewCriterion) ([]orchestration.ValidationResult, bool, error)
}

var _ LaneGateVerifier = (*orchestration.JobRun)(nil)

// RunLaneVerifyGates runs the lane's gates in order on the committed tip
// (SF-VG-04, SF-D-20, plan #2361 seam 2): provenance (SF-VG-02) first, while
// the clone is still clean; then the merge into main (SF-VG-03); then every
// project verify command through the verifier, once, on the merged tree.
//
// The first refusing gate ends the run: later gates neither run nor log. A
// gate that ran and said no is a verdict with a nil error. A runner or
// verifier failure is an infrastructure failure, not a code verdict: it is
// returned as a wrapped error with a zero verdict.
func RunLaneVerifyGates(ctx context.Context, runner LaneCommandRunner, verifier LaneGateVerifier, in LaneVerifyInput) (LaneVerdict, error) {
	if runner == nil {
		return LaneVerdict{}, errors.New("sdlc: lane verify: no command runner")
	}
	if verifier == nil {
		return LaneVerdict{}, errors.New("sdlc: lane verify: no verifier")
	}
	if !isFullHexSHA(in.MainSHA) {
		return LaneVerdict{}, fmt.Errorf("sdlc: lane verify: main %q is not a full hex commit SHA", redactSecrets(in.MainSHA))
	}

	verdict := LaneVerdict{MainSHA: in.MainSHA}

	// SF-VG-02 provenance, before anything can dirty the clone.
	prov, err := VerifyLaneProvenance(ctx, runner, LaneProvenanceInput{
		BaseRef:             in.LaneBaseRef,
		TipSHA:              in.TipSHA,
		AllowedSignersPath:  in.AllowedSignersPath,
		SSHKeygenPath:       in.SSHKeygenPath,
		AgentEmail:          in.AgentEmail,
		TrustedSignerKeys:   in.TrustedSignerKeys,
		CheckoutAuthorName:  in.CheckoutAuthorName,
		CheckoutAuthorEmail: in.CheckoutAuthorEmail,
		CheckoutSigningKey:  in.CheckoutSigningKey,
	})
	if err != nil {
		return LaneVerdict{}, fmt.Errorf("sdlc: lane verify: provenance: %w", err)
	}
	if !prov.Passed {
		log := string(prov.Check) + " at " + prov.Commit + ": " + prov.Detail
		verdict.Gates = append(verdict.Gates, LaneGateLog{Gate: LaneGateProvenance, Name: string(LaneGateProvenance), Log: log})
		verdict.Gate, verdict.Check, verdict.Commit, verdict.Detail = LaneGateProvenance, string(prov.Check), prov.Commit, prov.Detail
		return verdict, nil
	}
	verdict.Gates = append(verdict.Gates, LaneGateLog{Gate: LaneGateProvenance, Name: string(LaneGateProvenance), Passed: true, Log: "passed"})

	// SF-VG-03 the tip merges into main.
	merge, err := VerifyLaneMergeTree(ctx, runner, in.MainSHA, in.TipSHA)
	if err != nil {
		return LaneVerdict{}, fmt.Errorf("sdlc: lane verify: merge-tree: %w", err)
	}
	if !merge.Clean {
		detail := truncateLaneStderr(redactSecrets("conflicts: " + strings.Join(merge.Conflicts, ", ")))
		verdict.Gates = append(verdict.Gates, LaneGateLog{Gate: LaneGateMergeTree, Name: string(LaneGateMergeTree), ExitCode: 1, Log: detail})
		verdict.Gate, verdict.Check, verdict.Detail = LaneGateMergeTree, laneCheckConflict, detail
		return verdict, nil
	}
	verdict.Gates = append(verdict.Gates, LaneGateLog{Gate: LaneGateMergeTree, Name: string(LaneGateMergeTree), Passed: true, Log: "clean, tree " + merge.Tree})

	// The project's verify commands, through the job's Verify seam.
	criteria := verificationCriteria(in.Commands)
	if len(criteria) == 0 {
		verdict.Gate, verdict.Check = LaneGateProjectVerify, laneCheckNoCommands
		verdict.Detail = "the project names no verify command"
		return verdict, nil
	}
	// The commands judge the tree the merge lands, not the branch as it
	// stands: a branch can pass alone and fail on main, or fail on a defect
	// main has fixed. The merged tree goes into the index and the working
	// tree with HEAD left at the tip, and the tip is put back afterwards,
	// whatever the verifier answered.
	if err := laneCheckoutTree(ctx, runner, merge.Tree); err != nil {
		return LaneVerdict{}, fmt.Errorf("sdlc: lane verify: check out merge result %s: %w", merge.Tree, err)
	}
	results, passed, err := verifier.Verify(ctx, criteria)
	// The commands leave build output in the clone, and provenance refuses
	// any untracked or ignored file, so a second run on the same tip would
	// be refused as a dirty clone. Provenance has passed above, which
	// proved the clone held no untracked and no ignored file: everything
	// the clean removes, the commands made. The tip is put back even when
	// the clean fails, and that read-tree stays the run's last command.
	after := context.WithoutCancel(ctx)
	cleaned := laneCleanClone(after, runner)
	if cleaned != nil {
		cleaned = fmt.Errorf("sdlc: lane verify: clean the verify output: %w", cleaned)
	}
	restored := laneCheckoutTree(after, runner, in.TipSHA)
	if restored != nil {
		restored = fmt.Errorf("sdlc: lane verify: put tip %s back: %w", in.TipSHA, restored)
	}
	if err != nil {
		return LaneVerdict{}, errors.Join(fmt.Errorf("sdlc: lane verify: project verify: %w", err), cleaned, restored)
	}
	if cleaned != nil || restored != nil {
		return LaneVerdict{}, errors.Join(cleaned, restored)
	}
	if passed && len(results) != len(criteria) {
		return LaneVerdict{}, fmt.Errorf("sdlc: lane verify: project verify passed with %d results for %d commands",
			len(results), len(criteria))
	}
	refused := -1
	for i, result := range results {
		name := result.Name
		if i < len(criteria) {
			name = criteria[i].Name
		}
		summary := verificationSummary(result)
		verdict.Gates = append(verdict.Gates, LaneGateLog{Gate: LaneGateProjectVerify, Name: name,
			Passed: result.Passed, ExitCode: result.ExitCode, Log: summary})
		if !result.Passed && refused < 0 {
			refused = i
			verdict.Gate, verdict.Check, verdict.Detail = LaneGateProjectVerify, name, firstLine(summary)
		}
	}
	if refused >= 0 {
		return verdict, nil
	}
	if !passed {
		// Fails closed: the verifier said no without naming a failing command.
		verdict.Gate, verdict.Check = LaneGateProjectVerify, "verify_failed"
		verdict.Detail = "the verifier refused with no failing command"
		return verdict, nil
	}
	verdict.Passed = true
	return verdict, nil
}

// laneCheckoutTree puts treeish into the clone's index and working tree under
// the same git pinning as the other gates, leaving HEAD where it is. A run
// that cannot start or exits non-zero is an error.
func laneCheckoutTree(ctx context.Context, runner LaneCommandRunner, treeish string) error {
	return laneCloneCommand(ctx, runner, "read-tree", "-u", "--reset", treeish)
}

// laneCleanClone removes every untracked and ignored file and directory from
// the clone, nested repositories included, under the same git pinning. It
// may only run once provenance has passed: then nothing it removes predates
// the verify commands.
func laneCleanClone(ctx context.Context, runner LaneCommandRunner) error {
	return laneCloneCommand(ctx, runner, "clean", "-ffdx", "-q")
}

// laneCloneCommand runs one pinned git command in the clone. A run that
// cannot start or exits non-zero is an error.
func laneCloneCommand(ctx context.Context, runner LaneCommandRunner, args ...string) error {
	res, err := runner.Exec(ctx, laneProvenanceGit(args...))
	switch {
	case err != nil:
		return err
	case res == nil:
		return errors.New("runner returned no result")
	case res.ExitCode != 0:
		return fmt.Errorf("git %s exited %d: %s", args[0], res.ExitCode, truncateLaneStderr(redactSecrets(strings.TrimSpace(res.Stderr))))
	}
	return nil
}
