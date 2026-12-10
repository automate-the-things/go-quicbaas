//go:build mcp && rag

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

package mcp

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// RAGIngestRootNotConfiguredError is returned by the RAG index tools when no
// ingest root is configured, so no path input can be validated.
type RAGIngestRootNotConfiguredError struct{}

// Error implements error and names the setting to configure.
func (e *RAGIngestRootNotConfiguredError) Error() string {
	return "rag index: no ingest root is configured; set rag.ingest_root (QUICBAAS_RAG_INGEST_ROOT) to the directory the index tools may read"
}

// ErrorCode classifies the refusal as a failed precondition, so the MCP
// caller sees the message.
func (e *RAGIngestRootNotConfiguredError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrPreconditionFailed
}

// RAGIndexPathOutsideRootError is returned when a path given to a RAG index
// tool does not resolve inside the configured ingest root.
type RAGIndexPathOutsideRootError struct {
	// Path is the path as the caller gave it.
	Path string
}

// Error implements error. The configured root is not included.
func (e *RAGIndexPathOutsideRootError) Error() string {
	return "rag index: path " + e.Path + " is not inside the configured ingest root"
}

// ErrorCode classifies the refusal as invalid input.
func (e *RAGIndexPathOutsideRootError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrInvalidInput
}

// RAGIngestRootUnresolvedError is returned when the configured ingest root
// cannot be made absolute or resolved through symlinks.
type RAGIngestRootUnresolvedError struct {
	// Cause is the underlying resolution error; it is not shown to callers.
	Cause error
}

// Error implements error without the cause text.
func (e *RAGIngestRootUnresolvedError) Error() string {
	return "rag index: the configured ingest root (rag.ingest_root) cannot be resolved"
}

// Unwrap returns the underlying resolution error.
func (e *RAGIngestRootUnresolvedError) Unwrap() error { return e.Cause }

// ErrorCode classifies the refusal as a failed precondition.
func (e *RAGIngestRootUnresolvedError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrPreconditionFailed
}

// withinRoot reports whether p is root itself or lies below it, comparing
// whole path elements so that a sibling sharing a name prefix is not inside.
func withinRoot(root, p string) bool {
	if p == root {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(root, sep) {
		sep = ""
	}
	return strings.HasPrefix(p, root+sep)
}

// confineToIngestRoot validates the path input p against the ingest root and
// returns the path to read: p cleaned and resolved through symlinks. p must
// be absolute and lie inside root both before and after resolution.
func confineToIngestRoot(root, p string) (string, error) {
	if root == "" {
		return "", &RAGIngestRootNotConfiguredError{}
	}
	absRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return "", &RAGIngestRootUnresolvedError{Cause: err}
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", &RAGIngestRootUnresolvedError{Cause: err}
	}
	// A path may name the root as configured or as resolved (a project scan
	// yields matches below the resolved root).
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) || (!withinRoot(absRoot, clean) && !withinRoot(resolvedRoot, clean)) {
		return "", &RAGIndexPathOutsideRootError{Path: p}
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", &RAGIndexFileReadError{Path: p, Cause: err}
	}
	if !withinRoot(resolvedRoot, resolved) {
		return "", &RAGIndexPathOutsideRootError{Path: p}
	}
	return resolved, nil
}

// openIngestRoot opens an os.Root on the resolved ingest root and returns it
// with readPath's name relative to that root. readPath is a path returned by
// confineToIngestRoot.
func openIngestRoot(root, readPath string) (*os.Root, string, error) {
	absRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return nil, "", &RAGIngestRootUnresolvedError{Cause: err}
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, "", &RAGIngestRootUnresolvedError{Cause: err}
	}
	rel, err := filepath.Rel(resolvedRoot, readPath)
	if err != nil {
		return nil, "", &RAGIndexPathOutsideRootError{Path: readPath}
	}
	r, err := os.OpenRoot(resolvedRoot)
	if err != nil {
		return nil, "", &RAGIngestRootUnresolvedError{Cause: err}
	}
	return r, rel, nil
}

// readInIngestRoot reads readPath (as returned by confineToIngestRoot)
// through an os.Root opened on the ingest root, so a file or directory
// element replaced by a symlink leaving the root after the check is refused
// at read time.
func readInIngestRoot(root, readPath string) ([]byte, error) {
	r, rel, err := openIngestRoot(root, readPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.ReadFile(rel)
}

// statInIngestRoot stats readPath (as returned by confineToIngestRoot)
// through an os.Root opened on the ingest root.
func statInIngestRoot(root, readPath string) (fs.FileInfo, error) {
	r, rel, err := openIngestRoot(root, readPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.Stat(rel)
}
