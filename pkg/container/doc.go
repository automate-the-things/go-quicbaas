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

// Package container is the contract of a container launch: the runtime a
// container is started with and its optional interfaces, the launch
// specification and the types it is made of, image references and digests, the
// trust levels, and the seams a measured launch is checked through.
//
// It is a leaf: it names a launch and links no runtime. The runtimes are in
// internal/containerruntime, and the runtime that measures and attests a
// launch over any other is in internal/containerruntime/attesting.
package container
