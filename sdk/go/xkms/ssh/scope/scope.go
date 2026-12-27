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

// Package scope re-exports go-xkms's SSH scope helpers.
package scope

import xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

type Scope = xkmssdk.SSHScope

const Service = xkmssdk.SSHScopeService
