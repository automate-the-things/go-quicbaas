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

// Package container is the contract of a container launch. It holds the typed
// errors a launch and its runtime report, how a container's process exited,
// the image lifecycle errors, the rules a container's environment must meet,
// the command run inside a running container and its result, the labels and
// records of the containers a daemon owns, and the block volume a workload
// claims.
//
// It is a leaf: it names a launch and links no runtime. The runtime, the launch
// specification and the measured launch are in pkg/orchestration.
package container
