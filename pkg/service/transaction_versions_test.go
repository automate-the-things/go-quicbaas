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
	"context"
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/qrdbnode"
)

// TestTransactionService_Transaction_ReportsRealVersions_RealNode drives
// transactions against a real qrdb node and requires each committed put's
// reply to carry the key's stored version and the reply to carry qrdb's
// commit revision: the version grows by one per write of the key, a version
// compare on the reported version holds, a key another write touched later
// still reports the version this transaction wrote, and a delete reports 0.
func TestTransactionService_Transaction_ReportsRealVersions_RealNode(t *testing.T) {
	n := qrdbnode.Shared(t)
	svc := createTestService(t, withQRDBClientProvider(&realNodeProvider{client: n.Node.Client()}))
	t.Cleanup(func() { svc.Close() })

	ctx, cancel := context.WithTimeout(
		tenantctx.WithTenant(context.Background(), fmt.Sprintf("tx3744-%d", time.Now().UnixNano())),
		30*time.Second)
	defer cancel()

	var lastRevision uint64
	for want := uint64(1); want <= 3; want++ {
		resp := runTxn(t, svc, ctx, putUser(fmt.Sprintf(`{"n":%d}`, want)))
		require.True(t, resp.Succeeded)
		require.Len(t, resp.Responses, 1)
		assert.Empty(t, resp.Responses[0].Error)
		assert.Equal(t, want, resp.Responses[0].Version, "write %d of user 1", want)
		assert.Greater(t, resp.Revision, lastRevision, "the commit revision grows")
		lastRevision = resp.Revision
	}

	// A compare on the reported version holds; the branch writes user 1 and
	// user 2 together, each reporting its own version at the commit.
	resp := runTxn(t, svc, ctx, &TransactionRequest{
		Compare: []*CompareCondition{{
			EntityType: "user", ID: 1, Target: CompareTargetVersion, Operator: CompareOperatorEqual, Version: 3,
		}},
		Success: []*TransactionOp{
			{OpType: TransactionOpTypePut, EntityType: "user", ID: 1, Data: []byte(`{"n":4}`)},
			{OpType: TransactionOpTypePut, EntityType: "user", ID: 2, Data: []byte(`{"n":1}`)},
		},
	})
	require.True(t, resp.Succeeded, "user 1 is at version 3, as the replies reported")
	require.Len(t, resp.Responses, 2)
	assert.Equal(t, uint64(4), resp.Responses[0].Version)
	assert.Equal(t, uint64(1), resp.Responses[1].Version)
	assert.Empty(t, resp.Responses[0].Error)
	assert.Empty(t, resp.Responses[1].Error)

	resp = runTxn(t, svc, ctx, deleteUser())
	require.True(t, resp.Succeeded)
	require.Len(t, resp.Responses, 1)
	assert.Zero(t, resp.Responses[0].Version, "a deleted key has no version")
	assert.Empty(t, resp.Responses[0].Error)
}

// versionReader is an MVCC client whose GetAtRevision answers from fixed
// results and records the revision it was asked for.
type versionReader struct {
	qrdbtransport.MVCCClient
	kv        *qrdbtransport.MVCCKeyValue
	err       error
	revisions []int64
}

func (v *versionReader) GetAtRevision(_ context.Context, _ string, revision int64, _ ...qrdbtransport.ReadOption) (*qrdbtransport.MVCCKeyValue, error) {
	v.revisions = append(v.revisions, revision)
	return v.kv, v.err
}

func mvccFrom(v *versionReader) func() (qrdbtransport.MVCCClient, error) {
	return func() (qrdbtransport.MVCCClient, error) { return v, nil }
}

// noMVCC resolves the MVCC client of a qrdb client whose transport offers
// none, as the service does.
func noMVCC() (qrdbtransport.MVCCClient, error) {
	client, err := qrdbsdk.NewClient(&svcBoostMockTransport{})
	if err != nil {
		return nil, err
	}
	return mvccClient(client)
}

func putOps() ([]*TransactionOp, []qrdbtransport.Op) {
	return []*TransactionOp{{OpType: TransactionOpTypePut, EntityType: "user", ID: 7, Data: []byte("x")}},
		[]qrdbtransport.Op{{Type: qrdbtransport.OpPut, Key: []byte("user:7"), Value: []byte("x")}}
}

func TestTransactionOpResponses_ReadsVersionAtCommitRevision(t *testing.T) {
	mvcc := &versionReader{kv: &qrdbtransport.MVCCKeyValue{Version: 9}}
	ops, qops := putOps()
	result := &qrdbtransport.TransactionResponse{Succeeded: true, Revision: 42, Responses: []qrdbtransport.OpResponse{{Succeeded: true}}}

	resps := transactionOpResponses(context.Background(), mvccFrom(mvcc), ops, qops, result)
	require.Len(t, resps, 1)
	assert.Equal(t, uint64(9), resps[0].Version)
	assert.Empty(t, resps[0].Error)
	assert.Equal(t, []int64{42}, mvcc.revisions, "the version is read at the transaction's own revision")
}

// A version that cannot be read does not undo or hide the committed write:
// the operation still reports success, version 0 and the read's error.
func TestTransactionOpResponses_VersionReadFailureIsReported(t *testing.T) {
	cases := map[string]struct {
		mvcc     func() (qrdbtransport.MVCCClient, error)
		revision int64
		wantErr  string
	}{
		"read error":         {mvcc: mvccFrom(&versionReader{err: stderrors.New("boom")}), revision: 5, wantErr: "boom"},
		"key absent":         {mvcc: mvccFrom(&versionReader{}), revision: 5, wantErr: "key absent at revision 5"},
		"negative version":   {mvcc: mvccFrom(&versionReader{kv: &qrdbtransport.MVCCKeyValue{Version: -1}}), revision: 5, wantErr: "negative key version -1"},
		"no commit revision": {mvcc: mvccFrom(&versionReader{kv: &qrdbtransport.MVCCKeyValue{Version: 3}}), revision: 0, wantErr: "no commit revision"},
		"no MVCC transport":  {mvcc: noMVCC, revision: 5, wantErr: "qrdb transport offers no MVCC reads"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ops, qops := putOps()
			result := &qrdbtransport.TransactionResponse{Succeeded: true, Revision: tc.revision, Responses: []qrdbtransport.OpResponse{{Succeeded: true}}}

			resps := transactionOpResponses(context.Background(), tc.mvcc, ops, qops, result)
			require.Len(t, resps, 1)
			assert.True(t, resps[0].Success)
			assert.Zero(t, resps[0].Version)
			assert.Contains(t, resps[0].Error, "read version of user 7")
			assert.Contains(t, resps[0].Error, tc.wantErr)
		})
	}
}

// An operation qrdb did not apply, and a delete, read no version.
func TestTransactionOpResponses_NoVersionReadForDeleteOrFailedOp(t *testing.T) {
	mvcc := &versionReader{kv: &qrdbtransport.MVCCKeyValue{Version: 9}}
	ops := []*TransactionOp{
		{OpType: TransactionOpTypeDelete, EntityType: "user", ID: 1},
		{OpType: TransactionOpTypePut, EntityType: "user", ID: 2, Data: []byte("x")},
	}
	qops := []qrdbtransport.Op{
		{Type: qrdbtransport.OpDelete, Key: []byte("user:1")},
		{Type: qrdbtransport.OpPut, Key: []byte("user:2"), Value: []byte("x")},
	}
	result := &qrdbtransport.TransactionResponse{Succeeded: true, Revision: 8, Responses: []qrdbtransport.OpResponse{{Succeeded: true}, {Succeeded: false}}}

	resps := transactionOpResponses(context.Background(), mvccFrom(mvcc), ops, qops, result)
	require.Len(t, resps, 2)
	assert.Zero(t, resps[0].Version)
	assert.False(t, resps[1].Success)
	assert.Zero(t, resps[1].Version)
	assert.Empty(t, mvcc.revisions)
}
