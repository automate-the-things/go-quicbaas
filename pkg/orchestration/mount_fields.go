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

// Spawn-request fields a bind-mount source can arrive on. They name the
// offending field in a mountpolicy.MountNotAllowedError so an operator reading
// the denial knows which part of the spawn request to fix.
const (
	// MountFieldWorkDir is the resolved work directory, which the sandbox
	// spawn paths bind-mount into the container.
	MountFieldWorkDir = "work_dir"

	// MountFieldExtraMounts is SpawnSessionRequest.ExtraMounts.
	MountFieldExtraMounts = "extra_mounts"

	// MountFieldContainerConfig is SpawnSessionRequest.ContainerConfig.Mounts,
	// the caller-supplied full container spec.
	MountFieldContainerConfig = "container_config.mounts"
)
