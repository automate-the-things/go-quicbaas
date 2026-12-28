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

package grpc

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginset"
)

// TestToGRPCError_NotCompiledIsUnimplemented proves a plugin compiled out
// answers codes.Unimplemented naming the plugin and its tag on gRPC (and on
// Unix, which serves the same handlers), bare or wrapped in an internal error.
func TestToGRPCError_NotCompiledIsUnimplemented(t *testing.T) {
	nc := pluginset.NotCompiled("agents", "plugin_agents")
	cases := map[string]error{
		"bare":             nc,
		"fmt-wrapped":      fmt.Errorf("dispatch: %w", nc),
		"internal-qberror": &errors.QBError{Code: errors.ErrInternal, Op: "dispatch", Err: nc},
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			st, ok := status.FromError(ToGRPCError(err))
			if !ok {
				t.Fatalf("ToGRPCError(%v) is not a status error", err)
			}
			if st.Code() != codes.Unimplemented {
				t.Fatalf("code = %v, want Unimplemented", st.Code())
			}
			for _, want := range []string{`"agents"`, `"plugin_agents"`} {
				if !strings.Contains(st.Message(), want) {
					t.Fatalf("message %q does not name %s", st.Message(), want)
				}
			}
		})
	}
}
