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

// Package pluginhost is the host for sandboxed plugins. It is compiled only
// with the build tag quicbaas_plugin_host, which is off by default. Without
// the tag a binary has no plugin channel and no code that opens one: this file
// and gate_off.go are all that is left, and Require refuses.
//
// Every other file of this package that is not a test carries the tag.
// test/buildgates checks that.
package pluginhost

import (
	"errors"
	"fmt"
)

// BuildTag is the build tag that compiles the plugin host.
const BuildTag = "quicbaas_plugin_host"

// ErrNotBuilt is the sentinel for a plugin host asked for in a build without
// the tag. Match it with errors.Is.
var ErrNotBuilt = errors.New("plugin host is not compiled into this build")

// Require returns nil in a build with the tag. Without it the error wraps
// ErrNotBuilt and says how to build the plugin host in.
func Require() error {
	if Enabled {
		return nil
	}
	return fmt.Errorf("%w: it is off by default; rebuild with -tags %s (for example make build GO_BUILD_TAGS=%s)",
		ErrNotBuilt, BuildTag, BuildTag)
}
