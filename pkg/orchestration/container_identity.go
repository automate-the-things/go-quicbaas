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

import "github.com/jeremyhahn/go-quicbaas/pkg/container"

// containerIdentity is what a sandbox container is labelled with: who it runs
// for. It is decided before the launch so no label is ever a placeholder.
type containerIdentity struct {
	SessionID string
	JobID     string
	TenantID  string
}

// labels returns the container's label set: the identity plus the backend
// type and, when set, the owning daemon.
func (id containerIdentity) labels(agent, owner string) map[string]string {
	labels := map[string]string{
		container.ContainerAgentLabel:   agent,
		container.ContainerSessionLabel: id.SessionID,
	}
	if id.JobID != "" {
		labels[container.ContainerJobLabel] = id.JobID
	}
	if id.TenantID != "" {
		labels[container.ContainerTenantLabel] = id.TenantID
	}
	if owner != "" {
		labels[container.ContainerOwnerLabel] = owner
	}
	return labels
}
