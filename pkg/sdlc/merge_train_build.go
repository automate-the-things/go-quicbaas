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
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Building a train — git, in the train's container
// =============================================================================
//
// THE DAEMON RUNS NO GIT, here as everywhere. Every command below is an
// argument vector executed in the train's own container, in the checkout the
// shared seam made there (checkout.go), signing against the project's agent
// exactly as a worker's commit does (publish.go). The train is built the way a
// person would build it by hand: start from the target, merge each approved
// head on top in queue order, and push the result under a name nothing else
// uses.
//
// A MERGE, NEVER A REBASE OR A SQUASH. Each approved head stays an ancestor of
// the train, so the tree the pipeline tests is exactly "the target plus these
// changes" and nothing was rewritten to get there; how the train finally lands
// on the target is the project's strategy's decision, made at landing.

// auditTrainBuild is the audit event the build's commands are recorded under.
const auditTrainBuild = "sdlc:train_build"

// trainBuilder builds one train's branch in a container.
type trainBuilder interface {
	// Base answers the commit the checkout started from: the target's tip.
	Base() (string, error)

	// Add merges one approved head onto the train. It answers the train's new
	// head, or an ejection when the change cannot join the train — its branch
	// no longer carries the approved head, or it does not merge.
	Add(car TrainCar) (string, *TrainEjection, error)

	// Push publishes the train under its branch and answers the head pushed.
	Push(branch string) (string, error)

	// Evidence is every command run so far, for the job's audit trail.
	Evidence() string
}

// containerTrainBuilder is the trainBuilder that runs in the train's
// container.
type containerTrainBuilder struct {
	gitSteps

	// publisher pushes the train through the one path every publication
	// takes, which verifies every outgoing commit's signature first.
	publisher *publisher

	// project supplies the commit identity and the repository URL.
	project *orchestration.Project

	// signing is the agent the merge commits are signed against.
	signing *SigningSession

	// workDir is the checkout inside the container.
	workDir string

	// target is the branch the train is built on.
	target string
}

var _ trainBuilder = (*containerTrainBuilder)(nil)

// Base implements trainBuilder.
func (b *containerTrainBuilder) Base() (string, error) {
	result, err := b.run(b.workDir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Stdout), nil
}

// Add implements trainBuilder.
//
// The car is merged by the signed no-fast-forward branch merge
// (branch_merge.go), which records into the builder's own steps; a head it
// refuses is the car ejected, for the same reason and in the same words.
func (b *containerTrainBuilder) Add(car TrainCar) (string, *TrainEjection, error) {
	merger := &branchMerger{steps: &b.gitSteps, publisher: b.publisher, project: b.project, signing: b.signing, workDir: b.workDir}
	head, refusal, err := merger.merge(branchMergeHead{Branch: car.Branch, HeadSHA: car.HeadSHA, Message: trainMergeMessage(car)})
	if refusal != nil {
		return "", &TrainEjection{Reason: TrainEjectReason(refusal.Reason), Detail: refusal.Detail}, err
	}
	return head, nil, err
}

// Push implements trainBuilder.
func (b *containerTrainBuilder) Push(branch string) (string, error) {
	return b.publisher.Push(publishPlan{WorkDir: b.workDir, Branch: branch, Base: b.target})
}

// trainMergeMessage is the message of the commit that merges one change onto
// the train.
func trainMergeMessage(car TrainCar) string {
	return "Merge #" + strconv.Itoa(car.PullRequest) + ": " + strings.TrimSpace(car.Title)
}
