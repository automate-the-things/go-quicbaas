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

package mount

import (
	"path/filepath"
	"strings"
)

// SegmentFault says why value cannot be one path segment below a managed root,
// or returns "" when it can. A tenant or project identifier that is not a
// plain segment could name a directory outside the subtree it is joined to.
func SegmentFault(value string) string {
	switch {
	case value == "":
		return "must not be empty"
	case value == "." || value == "..":
		return "must not be a path traversal element"
	case strings.ContainsAny(value, `/\`):
		return "must not contain path separators"
	case strings.ContainsRune(value, 0):
		return "must not contain NUL bytes"
	}
	return ""
}

// WithinRoot reports whether path is root or lies below it. Both must be
// clean absolute paths; the test is textual and follows no symlink.
func WithinRoot(root, path string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}
