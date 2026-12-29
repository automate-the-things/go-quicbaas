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

package orchestration

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// SweepOwned removes every container this runtime's owner label claims.
//
// It is deliberately not "remove every quicbaas container": the name prefix
// says what launched a container, the label says WHICH daemon did, and only
// the second is safe to act on when a host runs more than one.
func (r *ExecContainerRuntime) SweepOwned(ctx context.Context, owner string) (container.ContainerSweep, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return container.ContainerSweep{}, &container.ContainerSweepRefusedError{
			Reason: "the sweep claims containers by owner label and was given no owner; " +
				"an unowned sweep could only be a sweep of everything",
		}
	}

	ids, err := r.ownedContainers(ctx, owner)
	if err != nil {
		return container.ContainerSweep{}, err
	}

	sweep := container.ContainerSweep{Owner: owner}
	for _, id := range ids {
		if removeErr := r.Remove(ctx, id); removeErr != nil {
			// A container that is already gone is the outcome asked for. Any
			// other refusal is reported: a sweep that could not be completed
			// is not a sweep, and the caller decides whether to start anyway.
			var notFound *container.ContainerNotFoundError
			if !errors.As(removeErr, &notFound) {
				return sweep, &container.ContainerSweepError{Owner: owner, ContainerID: id, Cause: removeErr}
			}
		}
		sweep.Removed = append(sweep.Removed, id)
		r.logger.Infof("container sweep: removed orphaned container %s left by a previous run", container.TruncateID(id))
	}
	return sweep, nil
}

// ownedContainers lists the ids, running or exited, that carry the owner
// label. Exited ones are included because a killed daemon's `--rm` never
// fired and the record is as much a leak as the process was.
func (r *ExecContainerRuntime) ownedContainers(ctx context.Context, owner string) ([]string, error) {
	cmd := exec.CommandContext(ctx, r.command,
		"ps", "-a", "--no-trunc", "--filter", "label="+container.ContainerOwnerLabel+"="+owner, "--format", "{{.ID}}")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, &container.ContainerSweepError{
			Owner: owner,
			Cause: &CommandError{Command: r.command, Op: "ps", Output: strings.TrimSpace(stderr.String())},
		}
	}
	var ids []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if id := strings.TrimSpace(line); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
