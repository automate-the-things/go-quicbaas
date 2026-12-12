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
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// chunkRecorder records the chunk text of every vector upsert.
type chunkRecorder struct {
	mu     sync.Mutex
	chunks []string
}

func (c *chunkRecorder) vectorService() *mockVectorService {
	return &mockVectorService{
		upsertVectorFunc: func(_ context.Context, req *service.UpsertVectorRequest) (*service.UpsertVectorResponse, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.chunks = append(c.chunks, fmt.Sprint(req.Metadata["chunk_text"]))
			return &service.UpsertVectorResponse{}, nil
		},
	}
}

func (c *chunkRecorder) contains(s string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, chunk := range c.chunks {
		if strings.Contains(chunk, s) {
			return true
		}
	}
	return false
}

func (c *chunkRecorder) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.chunks)
}

// ingestRootFixture builds a root dir and an outside dir holding escaped.go.
func ingestRootFixture(t *testing.T) (root, outside string) {
	t.Helper()
	root = t.TempDir()
	outside = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "escaped.go"), []byte("package escapedmarker\n"), 0o644))
	return root, outside
}

func newIngestRootRegistry(t *testing.T, root string) (*ToolRegistry, *chunkRecorder) {
	t.Helper()
	rec := &chunkRecorder{}
	reg := newRAGIndexFullRegistry(t, &mockEmbeddingService{}, rec.vectorService())
	if root != "" {
		reg.SetRAGIngestRoot(root)
	}
	return reg, rec
}

func indexFile(reg *ToolRegistry, path string) (interface{}, error) {
	return reg.executeRAGIndexFile(context.Background(), map[string]interface{}{
		"file_path": path,
		"namespace": "ns",
	})
}

func indexProject(reg *ToolRegistry, path, pattern string) (interface{}, error) {
	return reg.executeRAGIndexProject(context.Background(), map[string]interface{}{
		"project_path": path,
		"namespace":    "ns",
		"file_pattern": pattern,
	})
}

func resultFileCount(t *testing.T, result interface{}) interface{} {
	t.Helper()
	m, ok := result.(map[string]interface{})
	require.True(t, ok, "result is %T", result)
	return m["file_count"]
}

func TestRAGIngestRoot_NotConfigured(t *testing.T) {
	root, _ := ingestRootFixture(t)
	file := filepath.Join(root, "a.go")
	require.NoError(t, os.WriteFile(file, []byte("package a\n"), 0o644))
	reg, rec := newIngestRootRegistry(t, "")

	_, err := indexFile(reg, file)
	var notConfigured *RAGIngestRootNotConfiguredError
	require.True(t, errors.As(err, &notConfigured), "got %v", err)
	assert.Contains(t, err.Error(), "rag.ingest_root")

	_, err = indexProject(reg, root, "*.go")
	require.True(t, errors.As(err, &notConfigured), "got %v", err)
	assert.Contains(t, err.Error(), "rag.ingest_root")

	assert.Zero(t, rec.count())
}

func TestRAGIngestRoot_AbsolutePathOutsideRoot(t *testing.T) {
	root, outside := ingestRootFixture(t)
	reg, rec := newIngestRootRegistry(t, root)

	var outsideErr *RAGIndexPathOutsideRootError
	_, err := indexFile(reg, filepath.Join(outside, "escaped.go"))
	require.True(t, errors.As(err, &outsideErr), "got %v", err)

	_, err = indexProject(reg, outside, "*.go")
	require.True(t, errors.As(err, &outsideErr), "got %v", err)

	assert.Zero(t, rec.count())
}

func TestRAGIngestRoot_DotDotTraversal(t *testing.T) {
	root, outside := ingestRootFixture(t)
	reg, rec := newIngestRootRegistry(t, root)

	var outsideErr *RAGIndexPathOutsideRootError
	_, err := indexFile(reg, root+"/../"+filepath.Base(outside)+"/escaped.go")
	require.True(t, errors.As(err, &outsideErr), "got %v", err)

	result, err := indexProject(reg, root, "../"+filepath.Base(outside)+"/*.go")
	require.NoError(t, err)
	assert.EqualValues(t, 0, resultFileCount(t, result))
	assert.False(t, rec.contains("escapedmarker"))
}

func TestRAGIngestRoot_FileSymlinkOutOfRoot(t *testing.T) {
	root, outside := ingestRootFixture(t)
	link := filepath.Join(root, "link.go")
	require.NoError(t, os.Symlink(filepath.Join(outside, "escaped.go"), link))
	reg, rec := newIngestRootRegistry(t, root)

	var outsideErr *RAGIndexPathOutsideRootError
	_, err := indexFile(reg, link)
	require.True(t, errors.As(err, &outsideErr), "got %v", err)

	_, err = indexProject(reg, root, "*.go")
	require.NoError(t, err)
	assert.False(t, rec.contains("escapedmarker"))
}

func TestRAGIngestRoot_DirSymlinkInsideProjectWalk(t *testing.T) {
	root, outside := ingestRootFixture(t)
	proj := filepath.Join(root, "proj")
	require.NoError(t, os.Mkdir(proj, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(proj, "ok.go"), []byte("package okmarker\n"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(proj, "linkdir")))
	reg, rec := newIngestRootRegistry(t, root)

	result, err := indexProject(reg, proj, "*.go")
	require.NoError(t, err)
	assert.True(t, rec.contains("okmarker"))
	assert.False(t, rec.contains("escapedmarker"))
	assert.EqualValues(t, 1, resultFileCount(t, result))
}

func TestRAGIngestRoot_ProjectPathSymlinkOutOfRoot(t *testing.T) {
	root, outside := ingestRootFixture(t)
	projLink := filepath.Join(root, "projlink")
	require.NoError(t, os.Symlink(outside, projLink))
	reg, rec := newIngestRootRegistry(t, root)

	var outsideErr *RAGIndexPathOutsideRootError
	_, err := indexProject(reg, projLink, "*.go")
	require.True(t, errors.As(err, &outsideErr), "got %v", err)
	assert.Zero(t, rec.count())
}

func TestRAGIngestRoot_InsideRootIndexes(t *testing.T) {
	root, _ := ingestRootFixture(t)
	file := filepath.Join(root, "a.go")
	require.NoError(t, os.WriteFile(file, []byte("package insidemarker\n"), 0o644))

	reg, rec := newIngestRootRegistry(t, root)
	_, err := indexFile(reg, file)
	require.NoError(t, err)
	assert.True(t, rec.contains("insidemarker"))

	reg, rec = newIngestRootRegistry(t, root)
	result, err := indexProject(reg, root, "*.go")
	require.NoError(t, err)
	assert.True(t, rec.contains("insidemarker"))
	assert.EqualValues(t, 1, resultFileCount(t, result))
}

func TestRAGIngestRoot_RefusalsAreClassified(t *testing.T) {
	for _, err := range []error{
		&RAGIngestRootNotConfiguredError{},
		&RAGIndexPathOutsideRootError{Path: "/elsewhere/a.go"},
	} {
		res := ToolErrorResult(nil, "quicbaas_rag_index_file", err)
		require.NotNil(t, res)
		require.NotEmpty(t, res.Content)
		text, ok := res.Content[0].(mcpgo.TextContent)
		require.True(t, ok, "content is %T", res.Content[0])
		assert.NotEqual(t, qberrors.ServerFailureMessage, text.Text)
		assert.Equal(t, err.Error(), text.Text)
	}
}

func TestConfineToIngestRoot(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "a.go")
	require.NoError(t, os.WriteFile(inside, []byte("package a\n"), 0o644))
	resolvedRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	resolvedInside, err := filepath.EvalSymlinks(inside)
	require.NoError(t, err)

	tests := []struct {
		name    string
		root    string
		path    string
		want    string
		wantErr interface{}
	}{
		{name: "empty root", root: "", path: inside, wantErr: new(*RAGIngestRootNotConfiguredError)},
		{name: "relative path", root: root, path: "a.go", wantErr: new(*RAGIndexPathOutsideRootError)},
		{name: "root itself", root: root, path: root, want: resolvedRoot},
		{name: "sibling prefix", root: root, path: root + "x/a.go", wantErr: new(*RAGIndexPathOutsideRootError)},
		{name: "clean inside path", root: root, path: root + "/./sub/../a.go", want: resolvedInside},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := confineToIngestRoot(tc.root, tc.path)
			if tc.wantErr != nil {
				require.Error(t, err)
				assert.True(t, errors.As(err, tc.wantErr), "got %v", err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestRAGIngestRoot_FileSwappedForSymlinkAfterConfine(t *testing.T) {
	root, outside := ingestRootFixture(t)
	file := filepath.Join(root, "a.go")
	require.NoError(t, os.WriteFile(file, []byte("package a\n"), 0o644))

	readPath, err := confineToIngestRoot(root, file)
	require.NoError(t, err)

	require.NoError(t, os.Remove(file))
	require.NoError(t, os.Symlink(filepath.Join(outside, "escaped.go"), file))

	content, err := readInIngestRoot(root, readPath)
	require.Error(t, err)
	assert.NotContains(t, string(content), "escapedmarker")
}

func TestRAGIngestRoot_DirSwappedForSymlinkAfterConfine(t *testing.T) {
	root, outside := ingestRootFixture(t)
	sub := filepath.Join(root, "sub")
	require.NoError(t, os.Mkdir(sub, 0o755))
	file := filepath.Join(sub, "b.go")
	require.NoError(t, os.WriteFile(file, []byte("package b\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "b.go"), []byte("package escapedmarker\n"), 0o644))

	readPath, err := confineToIngestRoot(root, file)
	require.NoError(t, err)

	require.NoError(t, os.RemoveAll(sub))
	require.NoError(t, os.Symlink(outside, sub))

	content, err := readInIngestRoot(root, readPath)
	require.Error(t, err)
	assert.NotContains(t, string(content), "escapedmarker")

	_, err = statInIngestRoot(root, readPath)
	require.Error(t, err)
}

func TestRAGIngestRoot_InRootSymlinkStillReads(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target.go")
	require.NoError(t, os.WriteFile(target, []byte("package insidemarker\n"), 0o644))
	link := filepath.Join(root, "link.go")
	require.NoError(t, os.Symlink("target.go", link))

	readPath, err := confineToIngestRoot(root, link)
	require.NoError(t, err)

	content, err := readInIngestRoot(root, readPath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "insidemarker")

	// The link itself, named below the resolved root, also reads through the
	// helper: os.Root follows a symlink that stays inside the root.
	resolvedRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	viaLink := filepath.Join(resolvedRoot, "link.go")
	content, err = readInIngestRoot(root, viaLink)
	require.NoError(t, err)
	assert.Contains(t, string(content), "insidemarker")

	info, err := statInIngestRoot(root, viaLink)
	require.NoError(t, err)
	assert.False(t, info.IsDir())
}
