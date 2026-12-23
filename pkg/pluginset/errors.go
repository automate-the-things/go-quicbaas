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

// Package pluginset is go-quicbaas's side of the in-process plugins a
// distribution compiles in (SPEC row distribution-plugins, docs/plans/3810.md).
//
// It holds the one typed answer for a plugin whose build tag is off: every
// transport maps NotCompiledError to its unimplemented code (gRPC and Unix
// codes.Unimplemented, REST and QUIC 501 with code ErrNotImplemented, MCP
// MCPUnimplemented, embedded CodeUnimplemented) and keeps the plugin id and
// the tag in the message the caller reads.
package pluginset

import (
	stderrors "errors"
	"fmt"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// ErrNotCompiled is the class of NotCompiledError: errors.Is(err,
// ErrNotCompiled) holds for every plugin that is not compiled in, whichever
// plugin and tag it names.
var ErrNotCompiled = stderrors.New("plugin not compiled in")

// NotCompiledError answers a call into a plugin that this build does not
// contain because the plugin's build tag was off.
type NotCompiledError struct {
	// Plugin is the plugin id, as the distribution's lock names it.
	Plugin string
	// Tag is the build tag that compiles the plugin in.
	Tag string
}

// NotCompiled returns the typed not-compiled error for plugin, compiled in
// under tag.
func NotCompiled(plugin, tag string) *NotCompiledError {
	return &NotCompiledError{Plugin: plugin, Tag: tag}
}

// Error names the plugin and the tag; it describes the build the caller
// reached, not the server's state, so every transport returns it as is.
func (e *NotCompiledError) Error() string {
	return fmt.Sprintf("plugin %q is not compiled into this build (build tag %q)", e.Plugin, e.Tag)
}

// Is makes errors.Is(err, ErrNotCompiled) hold.
func (e *NotCompiledError) Is(target error) bool {
	return target == ErrNotCompiled
}

// ErrorCode is the error class every transport answers: ErrNotImplemented.
func (e *NotCompiledError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrNotImplemented
}

// AsNotCompiled returns the NotCompiledError in err's chain, or nil.
func AsNotCompiled(err error) *NotCompiledError {
	var nc *NotCompiledError
	if stderrors.As(err, &nc) {
		return nc
	}
	return nil
}
