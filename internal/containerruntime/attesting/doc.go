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

// Package attesting holds the container runtime that admits, measures and
// attests a launch over any container.ContainerRuntime.
//
// It is apart from internal/containerruntime because pkg/service builds it,
// and quicbaasd never links the runtime that package holds.
package attesting
