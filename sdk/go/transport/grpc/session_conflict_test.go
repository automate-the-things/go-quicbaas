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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// answeringTransport talks to a server that answers every RPC with answer.
func answeringTransport(t *testing.T, answer error) *Transport {
	t.Helper()
	srv := newHandlerServer(t, func(*grpc.Server) {},
		grpc.UnknownServiceHandler(func(interface{}, grpc.ServerStream) error { return answer }))
	return &Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: srv.dial(t)}
}

// TestSessionConflict_Codes: an ambiguous session is a conflict on every verb
// that ends sessions; each other answer, and each other verb, keeps its code.
func TestSessionConflict_Codes(t *testing.T) {
	byID := map[string]interface{}{"session_id": "s-1"}
	keep := map[string]interface{}{"keep_session_id": "s-1"}
	account := map[string]interface{}{"tenant_id": "t-1", "user_id": "10001"}
	ending := []struct {
		service, method string
		req             interface{}
	}{
		{"quicbaas.IAM.Session", "Revoke", byID},
		{"quicbaas.IAM.Session", "RevokeAll", account},
		{"quicbaas.IAM.Session", "RevokeOther", keep},
		{"quicbaas.IAM.Session", "RevokeOthers", keep},
		{"quicbaas.Auth", "RevokeSession", byID},
		{"quicbaas.Auth", "RevokeAllSessions", nil},
		{"quicbaas.Auth", "Logout", &service.LogoutRequest{AccessToken: "token"}},
	}
	code := func(t *testing.T, service, method string, req interface{}, answer error) errors.ErrorCode {
		t.Helper()
		_, err := answeringTransport(t, answer).Request(context.Background(), service, method, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), status.Convert(answer).Message())
		return errors.Code(err)
	}
	ambiguous := status.Error(codes.FailedPrecondition,
		"the session cannot be told apart from another login; ending all sessions ends it")
	unavailable := status.Error(codes.FailedPrecondition, "session ending is not available")
	duplicate := status.Error(codes.AlreadyExists, "user exists")
	for _, tt := range ending {
		t.Run(tt.service+"/"+tt.method, func(t *testing.T) {
			assert.Equal(t, errors.CodeConflict, code(t, tt.service, tt.method, tt.req, ambiguous))
			assert.Equal(t, errors.CodePreconditionFailed, code(t, tt.service, tt.method, tt.req, unavailable))
			assert.Equal(t, errors.CodeAlreadyExists, code(t, tt.service, tt.method, tt.req, duplicate))
		})
	}
	t.Run("another route", func(t *testing.T) {
		assert.Equal(t, errors.CodePreconditionFailed, code(t, "quicbaas.IAM.Session", "Get", byID, ambiguous))
		user := map[string]interface{}{"tenant_id": "t-1", "request": map[string]interface{}{
			"email": "a@example.com", "username": "alice"}}
		assert.Equal(t, errors.CodeAlreadyExists, code(t, "quicbaas.IAM.User", "Create", user, duplicate))
	})
}

// ambiguousLogout is a service whose sign-out finds an ambiguous session.
type ambiguousLogout struct{ service.QuicBaaS }

func (ambiguousLogout) Logout(context.Context, *service.LogoutRequest) (*service.LogoutResponse, error) {
	return nil, &iam.SessionEndAmbiguousError{}
}

// TestSessionConflict_ServerText: the answer of the real server is the one that
// convertSessionEndError recognises.
func TestSessionConflict_ServerText(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "console", Output: "stdout"})
	require.NoError(t, err)
	server, err := apigrpc.NewServer(ambiguousLogout{}, log, 1, "test")
	require.NoError(t, err)
	_, err = server.Logout(context.Background(), &pb.LogoutRequest{AccessToken: "token"})
	require.Error(t, err)
	assert.True(t, errors.IsConflict(convertSessionEndError(err, "test")), "%v", err)
}
