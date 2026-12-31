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

package service

import (
	"net/http"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginset"
)

// TestToGRPCError_NotCompiled proves the service-layer gRPC mapper answers a
// plugin compiled out with codes.Unimplemented, naming plugin and tag, even
// when an internal error wraps it.
func TestToGRPCError_NotCompiled(t *testing.T) {
	err := &dberrors.QBError{Code: dberrors.ErrInternal, Op: "dispatch", Err: pluginset.NotCompiled("sdlc", "plugin_sdlc")}
	st, ok := status.FromError(ToGRPCError(err))
	if !ok {
		t.Fatalf("ToGRPCError(%v) is not a status error", err)
	}
	if st.Code() != codes.Unimplemented {
		t.Fatalf("code = %v, want Unimplemented", st.Code())
	}
	for _, want := range []string{`"sdlc"`, `"plugin_sdlc"`} {
		if !strings.Contains(st.Message(), want) {
			t.Fatalf("message %q does not name %s", st.Message(), want)
		}
	}
}

// TestToHTTPStatus_NotCompiled proves the service-layer HTTP mapper answers a
// plugin compiled out with 501, bare or wrapped in an internal error.
func TestToHTTPStatus_NotCompiled(t *testing.T) {
	nc := pluginset.NotCompiled("sdlc", "plugin_sdlc")
	for _, err := range []error{nc, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "dispatch", Err: nc}} {
		if got := ToHTTPStatus(err); got != http.StatusNotImplemented {
			t.Fatalf("ToHTTPStatus(%v) = %d, want 501", err, got)
		}
	}
}
