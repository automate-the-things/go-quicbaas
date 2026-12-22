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

package embedded

import (
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginset"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestClassifyServiceError_NotCompiledIsUnimplemented proves the embedded
// transport answers a plugin compiled out with CodeUnimplemented, keeps the
// typed error as the cause and names plugin and tag, bare or wrapped in an
// internal service error.
func TestClassifyServiceError_NotCompiledIsUnimplemented(t *testing.T) {
	nc := pluginset.NotCompiled("agents", "plugin_agents")
	cases := map[string]error{
		"bare":             nc,
		"internal-qberror": &pkgerrors.QBError{Code: pkgerrors.ErrInternal, Op: "dispatch", Err: nc},
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			got := classifyServiceError("agents", "List", err)

			assert.Equal(t, sdkerrors.CodeUnimplemented, sdkerrors.Code(got))
			var found *pluginset.NotCompiledError
			require.True(t, stderrors.As(got, &found), "the typed error stays the cause")
			assert.Equal(t, "agents", found.Plugin)
			assert.Equal(t, "plugin_agents", found.Tag)
			assert.Contains(t, got.Error(), `"agents"`)
			assert.Contains(t, got.Error(), `"plugin_agents"`)
		})
	}
}
