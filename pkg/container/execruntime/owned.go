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

package execruntime

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// ListOwned returns the containers carrying the owner label with their
// identity labels and creation time. One ps names them and one inspect
// describes them all.
func (r *ExecContainerRuntime) ListOwned(ctx context.Context, owner string) ([]container.OwnedContainer, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil, &container.ContainerSweepRefusedError{Reason: "no owner label to list containers by"}
	}
	ids, err := r.ownedContainers(ctx, owner)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	args := append([]string{"inspect", "--format", ownedContainerFormat}, ids...)
	cmd := exec.CommandContext(ctx, r.command, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if runErr := cmd.Run(); runErr != nil {
		// A container removed between the ps and the inspect is the one
		// ordinary race here; the next pass sees a consistent host.
		if !isNotFoundOutput(stderr.String()) {
			return nil, &container.ContainerSweepError{
				Owner: owner,
				Cause: &CommandError{Command: r.command, Op: "inspect", Output: strings.TrimSpace(stderr.String())},
			}
		}
	}
	return parseOwnedContainers(stdout.String()), nil
}

// ownedContainerFormat is the inspect template ListOwned reads: one
// tab-separated line per container. A label the container lacks renders empty.
const ownedContainerFormat = `{{.Id}}	{{.Name}}	{{.Created}}	` +
	`{{index .Config.Labels "` + container.ContainerSessionLabel + `"}}	` +
	`{{index .Config.Labels "` + container.ContainerJobLabel + `"}}	` +
	`{{index .Config.Labels "` + container.ContainerTenantLabel + `"}}`

// parseOwnedContainers reads ownedContainerFormat output. A line with too few
// fields is skipped: it describes nothing the reaper could act on safely.
func parseOwnedContainers(out string) []container.OwnedContainer {
	var containers []container.OwnedContainer
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(fields) < 6 || strings.TrimSpace(fields[0]) == "" {
			continue
		}
		containers = append(containers, container.OwnedContainer{
			ID:        strings.TrimSpace(fields[0]),
			Name:      strings.TrimPrefix(strings.TrimSpace(fields[1]), "/"),
			CreatedAt: parseContainerCreated(strings.TrimSpace(fields[2])),
			SessionID: strings.TrimSpace(fields[3]),
			JobID:     strings.TrimSpace(fields[4]),
			TenantID:  strings.TrimSpace(fields[5]),
		})
	}
	return containers
}

// parseContainerCreated reads a container's creation time in docker's
// RFC 3339 form or podman's Go time.Time form. Anything else is zero, which
// the reaper treats as "cannot be proven old".
func parseContainerCreated(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999 -0700 MST"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
