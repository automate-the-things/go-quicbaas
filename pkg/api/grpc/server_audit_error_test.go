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

package grpc

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// sinkSecret is text only the audit sink knows: it must never reach a gRPC
// caller (#3060 item 1).
const sinkSecret = "qrdb shard 7 peer 10.0.0.9: wal /var/lib/quicbaas/audit.wal locked"

// auditSinkErrorCases are the errors a sink can return and the status a
// caller must get for each: a server-class error answers its code with the
// stable sentence, a request-class error keeps its text, as REST's
// handleServiceError answers them.
func auditSinkErrorCases() []struct {
	name     string
	err      error
	wantCode codes.Code
	wantMsg  string
} {
	return []struct {
		name     string
		err      error
		wantCode codes.Code
		wantMsg  string
	}{
		{"untyped sink error", stderrors.New(sinkSecret), codes.Internal, errMsgServerFailure},
		{"storage class", errors.Wrap(stderrors.New(sinkSecret), errors.ErrStorage, "audit.append"), errorCodeToGRPCCode(errors.ErrStorage), errMsgServerFailure},
		{"request class", errors.New(errors.ErrInvalidInput, "audit.append", "event_type is required"), codes.InvalidArgument, "event_type is required"},
	}
}

func TestAuditServer_RecordAuditEvent_SinkErrorIsClassified(t *testing.T) {
	for _, tc := range auditSinkErrorCases() {
		t.Run(tc.name, func(t *testing.T) {
			srv, svc := createTestAuditServer(t)
			svc.On("RecordAuditEvent", mock.Anything, "tenant-a", mock.Anything, false).Return("", tc.err)

			ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
			_, err := srv.RecordAuditEvent(ctx, &iampb.RecordAuditEventRequest{
				Event: &iampb.AuditEvent{EventType: "login", Category: "security", Outcome: "success"},
			})

			require.Error(t, err)
			st, ok := status.FromError(err)
			require.True(t, ok)
			assert.Equal(t, tc.wantCode, st.Code())
			assert.Contains(t, st.Message(), tc.wantMsg)
			assert.NotContains(t, st.Message(), sinkSecret)
		})
	}
}

func TestAuditServer_QueryAuditEvents_SinkErrorIsClassified(t *testing.T) {
	for _, tc := range auditSinkErrorCases() {
		t.Run(tc.name, func(t *testing.T) {
			srv, svc := createTestAuditServer(t)
			svc.On("QueryAuditEvents", mock.Anything, "tenant-a", mock.Anything).Return(nil, 0, tc.err)

			ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
			_, err := srv.QueryAuditEvents(ctx, &iampb.QueryAuditEventsRequest{})

			require.Error(t, err)
			st, ok := status.FromError(err)
			require.True(t, ok)
			assert.Equal(t, tc.wantCode, st.Code())
			assert.Contains(t, st.Message(), tc.wantMsg)
			assert.NotContains(t, st.Message(), sinkSecret)
		})
	}
}
