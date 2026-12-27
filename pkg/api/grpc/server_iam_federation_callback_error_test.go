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
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// failingTakeKV refuses every guarded delete with a backend error whose text
// must never reach a caller.
type failingTakeKV struct {
	*iamtest.TenantRoutingKV
	err error
}

func (k *failingTakeKV) CompareAndDelete(context.Context, string, []byte) (bool, error) {
	return false, k.err
}

// TestFederationServer_HandleFederatedCallback_FailedStateTakeIsSanitized
// drives a real federation manager whose state store cannot consume the
// state: the RPC answers a server status with errors.ServerFailureMessage, and
// the backend's text stays out of it, as on REST (#3671).
func TestFederationServer_HandleFederatedCallback_FailedStateTakeIsSanitized(t *testing.T) {
	const backendText = "shard 7 raft log corrupt at /var/lib/quicbaas/secret-path"
	states := iam.NewBackendStateStorage(&failingTakeKV{TenantRoutingKV: iamtest.NewTenantRoutingKV(), err: stderrors.New(backendText)}, nil)
	mgr, err := iam.NewFederationManager(
		iam.WithProviderStorage(iam.NewMemoryProviderStorage()),
		iam.WithLinkStorage(iam.NewMemoryFederationStorage()),
		iam.WithStateStorage(states),
		iam.WithFederationIdentityStore(&iam.IdentityStore{}),
	)
	require.NoError(t, err)
	state := &iam.LoginState{
		Nonce:      "state-take-fails",
		TenantID:   "t-1",
		ProviderID: "provider-1",
		ExpiresAt:  time.Now().Add(5 * time.Minute),
	}
	require.NoError(t, states.SaveState(context.Background(), state))

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	srv := NewFederationServer(mgr, log)

	_, err = srv.HandleFederatedCallback(callerContext("t-1"), &iampb.HandleFederatedCallbackRequest{
		State: state.Nonce, Code: "code-1",
	})
	require.Error(t, err)
	st, ok := status.FromError(err)
	require.True(t, ok)
	assert.Equal(t, codes.Internal, st.Code())
	assert.Equal(t, dberrors.ServerFailureMessage, st.Message())
	assert.NotContains(t, st.Message(), "raft log corrupt")
}

// TestFederationServer_HandleFederatedCallback_UntypedErrorIsSanitized pins
// that an error without a service code is a server failure too.
func TestFederationServer_HandleFederatedCallback_UntypedErrorIsSanitized(t *testing.T) {
	srv, mgr := newTestFederationServer(t)
	mgr.On("HandleCallback", mock.Anything, "state-1", "code-1").
		Return(nil, stderrors.New("open /etc/quicbaas/secrets/tenant-ca.key: permission denied"))

	_, err := srv.HandleFederatedCallback(callerContext("t-1"), &iampb.HandleFederatedCallbackRequest{
		State: "state-1", Code: "code-1",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
	assert.Equal(t, dberrors.ServerFailureMessage, status.Convert(err).Message())
}

// TestFederationServer_HandleFederatedCallback_RequestErrorKeepsMessage pins
// that a refusal describing the request still reaches the caller as it is.
func TestFederationServer_HandleFederatedCallback_RequestErrorKeepsMessage(t *testing.T) {
	srv, mgr := newTestFederationServer(t)
	refusal := dberrors.New(dberrors.ErrNotFound, "iam.federation.callback", "state not found")
	mgr.On("HandleCallback", mock.Anything, "state-1", "code-1").Return(nil, refusal)

	_, err := srv.HandleFederatedCallback(callerContext("t-1"), &iampb.HandleFederatedCallbackRequest{
		State: "state-1", Code: "code-1",
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, refusal.Error(), status.Convert(err).Message())
}
