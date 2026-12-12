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

//go:build !linux

package containerruntime

// appArmorEnabled reports whether the host has AppArmor enabled. AppArmor
// exists only on Linux, so elsewhere it never is. It is a variable so that
// tests can replace it.
var appArmorEnabled = func() bool { return false }
