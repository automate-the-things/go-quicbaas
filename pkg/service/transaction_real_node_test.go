package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/qrdbnode"
)

// realNodeProvider serves every shard from the shared real qrdb node. Close
// leaves the node's client open: the node is shared by the package's tests.
type realNodeProvider struct{ client *qrdbsdk.Client }

func (p *realNodeProvider) ForShard(uint64) (*qrdbsdk.Client, error) { return p.client, nil }
func (p *realNodeProvider) Close() error                             { return nil }
func (p *realNodeProvider) IsEmbedded() bool                         { return true }

// TestTransactionService_Transaction_MixedReadWrite_RealNode drives a
// transaction that reads and writes one key against a real qrdb node. A
// transaction carries no read: a Get answered outside qrdb's atomic
// transaction would see the branch's own writes and could fail after they
// committed. So a transaction holding a Get, in either branch, is refused
// with invalid input before any write is dispatched, and the seeded value
// stays as it was.
func TestTransactionService_Transaction_MixedReadWrite_RealNode(t *testing.T) {
	n := qrdbnode.Shared(t)
	svc := createTestService(t, withQRDBClientProvider(&realNodeProvider{client: n.Node.Client()}))
	t.Cleanup(func() { svc.Close() })

	// A tenant of its own: the node is shared and keeps state across tests.
	ctx, cancel := context.WithTimeout(
		tenantctx.WithTenant(context.Background(), fmt.Sprintf("tx1904-%d", time.Now().UnixNano())),
		30*time.Second)
	defer cancel()

	const seeded = `{"name":"seeded"}`
	const written = `{"name":"written"}`

	// Seed user 1 with a write-only transaction.
	runTxn(t, svc, ctx, putUser(seeded))

	cases := map[string]*TransactionRequest{
		// A Get then a Put on the seeded key, in the branch that runs.
		"get and put in success": {
			Success: []*TransactionOp{
				{OpType: TransactionOpTypeGet, EntityType: "user", ID: 1},
				{OpType: TransactionOpTypePut, EntityType: "user", ID: 1, Data: []byte(written)},
			},
		},
		// The compare holds, so the success branch's Put would run; the Get
		// sits only in the failure branch, which is not taken.
		"get only in failure": {
			Compare: []*CompareCondition{
				{EntityType: "user", ID: 1, Target: CompareTargetExists, Operator: CompareOperatorEqual},
			},
			Success: []*TransactionOp{
				{OpType: TransactionOpTypePut, EntityType: "user", ID: 1, Data: []byte(written)},
			},
			Failure: []*TransactionOp{
				{OpType: TransactionOpTypeGet, EntityType: "user", ID: 1},
			},
		},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			resp, err := svc.Transaction(ctx, req)
			require.Error(t, err)
			assert.Nil(t, resp)
			requireQBCode(t, err, qberrors.ErrInvalidInput)

			// The refusal came before the Put: the seeded value is unchanged.
			assert.Equal(t, seeded, string(getUserData(t, svc, ctx)))
		})
	}
}
