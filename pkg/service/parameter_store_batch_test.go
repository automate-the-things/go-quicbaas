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

package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// batchSetCounters reads the counters a batch set moves.
type batchSetCounters struct {
	set, bytes, encrypted, storageErrors float64
}

func readBatchSetCounters(t *testing.T, svc ParameterStoreService) batchSetCounters {
	t.Helper()
	m := svc.(*parameterStoreService).metrics
	require.NotNil(t, m)
	return batchSetCounters{
		set:           testutil.ToFloat64(m.parametersSet),
		bytes:         testutil.ToFloat64(m.bytesWritten),
		encrypted:     testutil.ToFloat64(m.encryptedOps),
		storageErrors: testutil.ToFloat64(m.operationErrors.WithLabelValues("batch_set", "storage")),
	}
}

// since is how far the counters moved from before.
func (c batchSetCounters) since(before batchSetCounters) batchSetCounters {
	return batchSetCounters{
		set:           c.set - before.set,
		bytes:         c.bytes - before.bytes,
		encrypted:     c.encrypted - before.encrypted,
		storageErrors: c.storageErrors - before.storageErrors,
	}
}

// newKVBatchService returns a parameter store service over the real kv
// parameter manager whose store refuses the record of refusedPath.
func newKVBatchService(t *testing.T, refusedPath string) (ParameterStoreService, *kvParameterManager) {
	t.Helper()
	pm, tr := openParams(t)
	tr.refuse = refuseParam(refusedPath)
	svc, err := NewParameterStoreService(pm, newParamStoreLoggerMock())
	require.NoError(t, err)
	return svc, pm
}

func batchOf(paths ...string) *interfaces.SetParametersRequest {
	req := &interfaces.SetParametersRequest{}
	for i, path := range paths {
		req.Parameters = append(req.Parameters, &interfaces.SetParameterRequest{
			Path: path, Value: []byte{byte('1' + i)}, Type: "string",
		})
	}
	return req
}

// A batch the store refuses at its second parameter answers no error and the
// outcome of each path: the first stored, the second failed with the stable
// server sentence, the third not tried. Only the first is stored, and the
// metrics count it alone and one storage error.
func TestSetParameters_PartlyStoredBatchReportsEachPath(t *testing.T) {
	svc, pm := newKVBatchService(t, "/app/b")
	ctx := tenantctx.WithSystem(context.Background())
	before := readBatchSetCounters(t, svc)

	resp, err := svc.SetParameters(ctx, batchOf("/app/a", "/app/b", "/app/c"))
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, []*interfaces.SetParameterResult{
		{Path: "/app/a", Created: true, Success: true},
		{Path: "/app/b", Error: dberrors.ServerFailureMessage},
		{Path: "/app/c", Error: batchSetNotTried},
	}, resp.Results)

	value, _, err := pm.Get(ctx, "/app/a", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("1"), value)
	for _, path := range []string{"/app/b", "/app/c"} {
		_, _, err := pm.Get(ctx, path, false)
		requireParamCode(t, err, dberrors.ErrNotFound)
	}

	after := readBatchSetCounters(t, svc)
	assert.Equal(t, batchSetCounters{set: 1, bytes: 1, storageErrors: 1}, batchSetCounters{
		set:           after.set - before.set,
		bytes:         after.bytes - before.bytes,
		storageErrors: after.storageErrors - before.storageErrors,
	})
}

// A batch whose first parameter fails stored nothing: it returns the error, as
// a batch that failed as a whole did before, and stores nothing.
func TestSetParameters_FirstParameterFailsReturnsError(t *testing.T) {
	svc, pm := newKVBatchService(t, "/app/a")
	ctx := tenantctx.WithSystem(context.Background())
	before := readBatchSetCounters(t, svc)

	resp, err := svc.SetParameters(ctx, batchOf("/app/a", "/app/b"))
	require.ErrorIs(t, err, errParamStorage)
	require.NotNil(t, resp)
	assert.Equal(t, []*interfaces.SetParameterResult{
		{Path: "/app/a", Error: dberrors.ServerFailureMessage},
		{Path: "/app/b", Error: batchSetNotTried},
	}, resp.Results)
	for _, path := range []string{"/app/a", "/app/b"} {
		_, _, err := pm.Get(ctx, path, false)
		requireParamCode(t, err, dberrors.ErrNotFound)
	}

	after := readBatchSetCounters(t, svc)
	assert.Equal(t, batchSetCounters{storageErrors: 1}, batchSetCounters{
		set:           after.set - before.set,
		bytes:         after.bytes - before.bytes,
		storageErrors: after.storageErrors - before.storageErrors,
	})
}

// A path that occurs twice has a result at each of its positions: the first
// stored, the second not tried after a failure between them.
func TestSetParameters_SamePathTwice(t *testing.T) {
	svc, pm := newKVBatchService(t, "/app/bad")
	ctx := tenantctx.WithSystem(context.Background())

	resp, err := svc.SetParameters(ctx, batchOf("/app/x", "/app/bad", "/app/x"))
	require.NoError(t, err)
	assert.Equal(t, []*interfaces.SetParameterResult{
		{Path: "/app/x", Created: true, Success: true},
		{Path: "/app/bad", Error: dberrors.ServerFailureMessage},
		{Path: "/app/x", Error: batchSetNotTried},
	}, resp.Results)

	value, _, err := pm.Get(ctx, "/app/x", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("1"), value, "the second /app/x was not tried")
}

// A batch that replaces a parameter and then fails reports the replaced one
// stored but not created.
func TestSetParameters_ReplacedParameterIsNotCreated(t *testing.T) {
	svc, pm := newKVBatchService(t, "/app/bad")
	ctx := tenantctx.WithSystem(context.Background())
	_, err := svc.SetParameters(ctx, batchOf("/app/old"))
	require.NoError(t, err)

	req := batchOf("/app/new", "/app/old", "/app/bad")
	resp, err := svc.SetParameters(ctx, req)
	require.NoError(t, err)
	require.Len(t, resp.Results, 3)
	assert.Equal(t, &interfaces.SetParameterResult{Path: "/app/new", Created: true, Success: true}, resp.Results[0])
	assert.Equal(t, &interfaces.SetParameterResult{Path: "/app/old", Created: false, Success: true}, resp.Results[1])
	assert.False(t, resp.Results[2].Created)
	assert.False(t, resp.Results[2].Success)

	value, _, err := pm.Get(ctx, "/app/old", false)
	require.NoError(t, err)
	assert.Equal(t, req.Parameters[1].Value, value)
}

// A path that occurs twice is created at its first position and replaced at
// its second.
func TestSetParameters_SamePathTwiceIsCreatedOnce(t *testing.T) {
	svc, _ := newKVBatchService(t, "/app/bad")
	resp, err := svc.SetParameters(tenantctx.WithSystem(context.Background()), batchOf("/app/x", "/app/x"))
	require.NoError(t, err)
	assert.Equal(t, []*interfaces.SetParameterResult{
		{Path: "/app/x", Created: true, Success: true},
		{Path: "/app/x", Created: false, Success: true},
	}, resp.Results)
}

// The encryption counter counts the stored parameters that have a key: not
// the ones without, and not one the batch never reached.
func TestSetParameters_CountsEncryptionPerStoredParameter(t *testing.T) {
	for name, tc := range map[string]struct {
		paths []string
		want  batchSetCounters
	}{
		"encrypted parameter not reached": {
			[]string{"/app/plain", "/app/bad", "/app/secret"},
			batchSetCounters{set: 1, bytes: 1, storageErrors: 1},
		},
		"encrypted parameter among plain ones": {
			[]string{"/app/plain", "/app/secret", "/app/other"},
			batchSetCounters{set: 3, bytes: 3, encrypted: 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, _ := newKVBatchService(t, "/app/bad")
			req := batchOf(tc.paths...)
			for _, p := range req.Parameters {
				if p.Path == "/app/secret" {
					p.KMSKeyID = "key-1"
				}
			}
			before := readBatchSetCounters(t, svc)
			_, err := svc.SetParameters(tenantctx.WithSystem(context.Background()), req)
			require.NoError(t, err)
			assert.Equal(t, tc.want, readBatchSetCounters(t, svc).since(before))
		})
	}
}

// A write the store applied and whose answer was lost is reported as
// unconfirmed: the result tells the caller to read the parameter first.
func TestSetParameters_LostAnswerIsReportedUnconfirmed(t *testing.T) {
	pm, tr := openParams(t)
	tr.lose = errorForParam("/app/b", context.DeadlineExceeded)
	svc, err := NewParameterStoreService(pm, newParamStoreLoggerMock())
	require.NoError(t, err)
	ctx := tenantctx.WithSystem(context.Background())
	before := readBatchSetCounters(t, svc)

	resp, err := svc.SetParameters(ctx, batchOf("/app/a", "/app/b", "/app/c"))
	require.NoError(t, err)
	assert.Equal(t, []*interfaces.SetParameterResult{
		{Path: "/app/a", Created: true, Success: true},
		{Path: "/app/b", Error: batchSetUnconfirmed},
		{Path: "/app/c", Error: batchSetNotTried},
	}, resp.Results)
	assert.Equal(t, batchSetCounters{set: 1, bytes: 1, storageErrors: 1}, readBatchSetCounters(t, svc).since(before))

	value, _, err := pm.Get(ctx, "/app/b", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("2"), value, "the store applied the write")
}

// loggedErrors keeps the error field of each log entry.
type loggedErrors struct {
	*paramStoreLoggerMock
	errs []error
}

func (l *loggedErrors) WithField(string, interface{}) interfaces.Logger { return l }

func (l *loggedErrors) WithFields(fields map[string]interface{}) interfaces.Logger {
	if err, ok := fields["error"].(error); ok {
		l.errs = append(l.errs, err)
	}
	return l
}

// The error of a batch whose first parameter was not stored keeps the code and
// the sentinel of its cause and carries the text of that parameter's result;
// the cause itself goes to the log only.
func TestSetParameters_ReturnedErrorCarriesTheResultText(t *testing.T) {
	scoped := paramTenantScopedPath("acme-corp", "/app/a")
	for name, tc := range map[string]struct {
		status interfaces.StoreBatchStatus
		code   dberrors.ErrorCode
		want   string
	}{
		"server failure": {interfaces.StoreBatchFailed, dberrors.ErrInternal, dberrors.ServerFailureMessage},
		"unconfirmed":    {interfaces.StoreBatchUnconfirmed, dberrors.ErrInternal, batchSetUnconfirmed},
		"request refused": {interfaces.StoreBatchFailed, dberrors.ErrConflict,
			"write /app/a: raft unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			cause := &dberrors.QBError{
				Code:    tc.code,
				Op:      "kvParameterManager.StoreBatch",
				Err:     fmt.Errorf("write %s: %w", scoped, errParamStorage),
				Context: map[string]interface{}{"key": scoped},
				Retry:   true,
			}
			pm := newParamManagerMock()
			pm.On("StoreBatch", mock.Anything, mock.Anything, true, (*interfaces.StoreOptions)(nil)).
				Return([]interfaces.StoreBatchOutcome{{Status: tc.status, Err: cause}, {}}, cause).Once()
			log := &loggedErrors{paramStoreLoggerMock: newParamStoreLoggerMock()}
			svc, err := NewParameterStoreService(pm, log)
			require.NoError(t, err)

			resp, err := svc.SetParameters(tenantctx.WithTenant(context.Background(), "acme-corp"), batchOf("/app/a", "/app/b"))
			require.ErrorIs(t, err, errParamStorage)
			require.NotNil(t, resp)
			assert.Equal(t, tc.want, resp.Results[0].Error)
			assert.EqualError(t, err, tc.want)

			var coded *dberrors.QBError
			require.ErrorAs(t, err, &coded)
			assert.Equal(t, tc.code, coded.Code)
			assert.True(t, coded.Retry)
			assert.NotContains(t, coded.Error(), "acme-corp")
			assert.Empty(t, coded.Context)
			assert.Equal(t, []error{cause}, log.errs, "the full cause is logged once")
		})
	}
}

// The reason of a failure that describes the request names the caller's path,
// never the tenant-scoped storage path.
func TestSetParameters_FailureReasonNamesCallerPath(t *testing.T) {
	pm := newParamManagerMock()
	svc, err := NewParameterStoreService(pm, newParamStoreLoggerMock())
	require.NoError(t, err)
	ctx := tenantctx.WithTenant(context.Background(), "acme-corp")
	refusal := dberrors.NewParameterExistsError(paramTenantScopedPath("acme-corp", "/app/b"))
	pm.On("StoreBatch", mock.Anything, mock.AnythingOfType("[]*interfaces.ParameterEntry"), true, (*interfaces.StoreOptions)(nil)).
		Return([]interfaces.StoreBatchOutcome{
			{Status: interfaces.StoreBatchStored},
			{Status: interfaces.StoreBatchFailed, Err: refusal},
			{Status: interfaces.StoreBatchNotTried},
		}, refusal).Once()

	resp, err := svc.SetParameters(ctx, batchOf("/app/a", "/app/b", "/app/c"))
	require.NoError(t, err)
	require.Len(t, resp.Results, 3)
	assert.True(t, resp.Results[0].Success)
	assert.False(t, resp.Results[1].Success)
	assert.False(t, resp.Results[1].Created)
	assert.Contains(t, resp.Results[1].Error, "/app/b")
	assert.NotContains(t, resp.Results[1].Error, "acme-corp")
	assert.NotContains(t, resp.Results[1].Error, paramTenantPrefix)
	assert.Equal(t, batchSetNotTried, resp.Results[2].Error)
	pm.AssertExpectations(t)
}
