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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// firstWriteFails is a parameter manager whose batch ends at its first entry.
// cause builds the failure from the path the store knows the entry by.
type firstWriteFails struct {
	interfaces.ParameterManager
	status interfaces.StoreBatchStatus
	cause  func(storePath string) error
	stored string
}

func (m *firstWriteFails) StoreBatch(_ context.Context, params []*interfaces.ParameterEntry, _ bool, _ *interfaces.StoreOptions) ([]interfaces.StoreBatchOutcome, error) {
	m.stored = params[0].Path
	err := m.cause(m.stored)
	outcomes := make([]interfaces.StoreBatchOutcome, len(params))
	outcomes[0] = interfaces.StoreBatchOutcome{Status: m.status, Err: err}
	return outcomes, err
}

// A batch set whose first write fails answers the status of the failure, and
// its message names neither the store's key nor the backend's cause.
func TestParameterStoreServer_SetParameters_FirstWriteFailureIsCallerSafe(t *testing.T) {
	storeFailure := func(cause error) func(string) error {
		return func(storePath string) error {
			return &errors.QBError{
				Code: errors.ErrInternal,
				Op:   "kvParameterManager.StoreBatch",
				Err:  fmt.Errorf("put %q: pebble on node-7: %w", storePath, cause),
			}
		}
	}
	for name, tc := range map[string]struct {
		status  interfaces.StoreBatchStatus
		cause   func(string) error
		code    codes.Code
		message string
	}{
		"storage failure": {
			interfaces.StoreBatchFailed, storeFailure(fmt.Errorf("disk full")),
			codes.Internal, errors.ServerFailureMessage,
		},
		"lost answer": {
			interfaces.StoreBatchUnconfirmed, storeFailure(context.DeadlineExceeded),
			codes.Internal, "not confirmed: the parameter may have been stored; read it before you try again",
		},
		"status of the store's transport": {
			interfaces.StoreBatchUnconfirmed, storeFailure(status.Error(codes.Unavailable, "pebble on node-7 is closing")),
			codes.Unavailable, "not confirmed: the parameter may have been stored; read it before you try again",
		},
		"parameter exists": {
			interfaces.StoreBatchFailed,
			func(storePath string) error { return errors.NewParameterExistsError(storePath) },
			codes.AlreadyExists, "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			log, err := logger.New(logger.LogConfig{Level: "error", Format: "console"})
			require.NoError(t, err)
			pm := &firstWriteFails{status: tc.status, cause: tc.cause}
			svc, err := service.NewParameterStoreService(pm, logger.NewAdapter(log))
			require.NoError(t, err)

			_, err = NewParameterStoreServer(svc, log).SetParameters(
				tenantctx.WithTenant(context.Background(), "acme-corp"),
				&pb.SetParametersRequest{Parameters: []*pb.SetParameterItem{{Path: "/app/a", Value: []byte("v")}}})
			require.Error(t, err)
			require.Contains(t, pm.stored, "acme-corp", "the store key names the tenant")

			answer := status.Convert(err)
			assert.Equal(t, tc.code, answer.Code())
			if tc.message != "" {
				assert.Equal(t, tc.message, answer.Message())
			}
			for _, internal := range []string{pm.stored, "acme-corp", "pebble", "node-7", "kvParameterManager"} {
				assert.NotContains(t, answer.Message(), internal)
			}
		})
	}
}
