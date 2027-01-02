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

package containerruntime

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPackageDeclaresNoAttestor states that this package holds no attestor of
// its own: a container launch is measured in one place, pkg/orchestration.
func TestPackageDeclaresNoAttestor(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		ast.Inspect(file, func(node ast.Node) bool {
			if ident, ok := node.(*ast.Ident); ok {
				assert.NotContains(t, strings.ToLower(ident.Name), "attestor", "%s", name)
			}
			return true
		})
		checked++
	}
	require.NotZero(t, checked)
}

// =============================================================================
// Error type — missing coverage paths
// =============================================================================

func TestContainerError_WithIDNoErr(t *testing.T) {
	err := &ContainerError{
		ContainerID: "ctr-123",
		Operation:   "start",
		Err:         nil,
	}
	assert.Equal(t, "container ctr-123: start", err.Error())
}

func TestContainerError_NoIDNoErr(t *testing.T) {
	err := &ContainerError{
		ContainerID: "",
		Operation:   "create",
		Err:         nil,
	}
	assert.Equal(t, "create", err.Error())
}

func TestImageError_WithRefNoErr(t *testing.T) {
	err := &ImageError{
		ImageRef:  "alpine:latest",
		Operation: "pull",
		Err:       nil,
	}
	assert.Equal(t, "image alpine:latest: pull", err.Error())
}

func TestImageError_NoRefNoErr(t *testing.T) {
	err := &ImageError{
		ImageRef:  "",
		Operation: "list",
		Err:       nil,
	}
	assert.Equal(t, "list", err.Error())
}

// =============================================================================
// Runtime — ensureDirectories with empty dir paths
// =============================================================================

func TestRuntime_EnsureDirectories_EmptyDirSkipped(t *testing.T) {
	tmpDir := t.TempDir()
	r := &Runtime{
		config: &RuntimeConfig{
			Root:           tmpDir + "/root",
			RunRoot:        tmpDir + "/runroot",
			TmpDir:         "",
			StaticDir:      "",
			VolumePath:     "",
			ImageStorePath: "",
		},
	}
	err := r.ensureDirectories()
	assert.NoError(t, err)
}

// =============================================================================
// Manager — ManagerConfig Validate edge case
// =============================================================================

func TestManagerConfig_Validate_ZeroMaxContainers(t *testing.T) {
	cfg := &ManagerConfig{
		Runtime:            DefaultRuntimeConfig(),
		MaxContainers:      0,
		DefaultStopTimeout: DefaultStopTimeout,
	}
	err := cfg.Validate()
	require.Error(t, err)
}
