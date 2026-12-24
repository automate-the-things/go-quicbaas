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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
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
		// REST echoes a not-allowed refusal (errors.DescribesRequest); so
		// must gRPC (#3853 finding 5).
		{"not-allowed request class", errors.New(errors.ErrNotAllowed, "audit.append", "the audit chain is append-only"), codes.PermissionDenied, "the audit chain is append-only"},
		// A sink that answers with a gRPC status of a server class must not
		// pass its text through, direct or wrapped (#3853 finding 2).
		{"internal status", status.Error(codes.Internal, sinkSecret), codes.Internal, errMsgServerFailure},
		{"wrapped unavailable status", fmt.Errorf("audit.append: %w", status.Error(codes.Unavailable, sinkSecret)), codes.Unavailable, errMsgServerFailure},
		{"request status keeps its text", status.Error(codes.InvalidArgument, "limit must be at most 1000"), codes.InvalidArgument, "limit must be at most 1000"},
		// A wrapped context error answers the sentinel's text, never the
		// wrapper's.
		{"wrapped deadline", fmt.Errorf("%s: %w", sinkSecret, context.DeadlineExceeded), codes.DeadlineExceeded, context.DeadlineExceeded.Error()},
		{"wrapped cancel", fmt.Errorf("%s: %w", sinkSecret, context.Canceled), codes.Canceled, context.Canceled.Error()},
		// An upstream timeout status is the upstream's text.
		{"deadline status", status.Error(codes.DeadlineExceeded, sinkSecret), codes.DeadlineExceeded, errMsgServerFailure},
		// REST answers a timeout class with a fixed text.
		{"timeout class", errors.Wrap(stderrors.New(sinkSecret), errors.ErrTimeout, "audit.append"), codes.DeadlineExceeded, errMsgServerFailure},
		// A leader loss is transient whatever server class wraps it, as on REST.
		{"service leader loss in storage class", errors.Wrap(&qrdbservice.NotLeaderError{ShardID: 7, LeaderAddress: sinkSecret}, errors.ErrStorage, "audit.append"), codes.Unavailable, errMsgServerFailure},
		{"transport leader loss in storage class", errors.Wrap(&qrdbtransport.NotLeaderError{ShardID: 7, LeaderAddress: sinkSecret}, errors.ErrStorage, "audit.append"), codes.Unavailable, errMsgServerFailure},
		{"bare leader loss", &qrdbservice.NotLeaderError{ShardID: 7, LeaderAddress: sinkSecret}, codes.Unavailable, errMsgServerFailure},
		// A failure that must not be replayed is final, even after a leader loss.
		{"replay-unsafe leader loss", iam.MarkReplayUnsafe(errors.Wrap(&qrdbservice.NotLeaderError{ShardID: 7, LeaderAddress: sinkSecret}, errors.ErrStorage, "audit.append")), codes.Internal, errMsgServerFailure},
		// A request-class status inside a server-class error is the server's.
		{"request status in storage class", errors.Wrap(status.Error(codes.InvalidArgument, sinkSecret), errors.ErrStorage, "audit.append"), codes.Internal, errMsgServerFailure},
		// A wrapped request-class status keeps its own text, not the wrapper's.
		{"wrapped request status", fmt.Errorf("%s: %w", sinkSecret, status.Error(codes.InvalidArgument, "limit must be at most 1000")), codes.InvalidArgument, "limit must be at most 1000"},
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
