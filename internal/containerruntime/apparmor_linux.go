// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

//go:build linux

package containerruntime

import "github.com/opencontainers/runc/libcontainer/apparmor"

// appArmorEnabled reports whether the host has AppArmor enabled, so that a
// configured profile can be applied. It is a variable so that tests can
// replace it.
var appArmorEnabled = apparmor.IsEnabled
