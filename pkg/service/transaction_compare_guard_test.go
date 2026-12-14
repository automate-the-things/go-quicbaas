package service

import (
	stderrors "errors"
	"math"
	"strconv"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// requireQBCode asserts that err is a *errors.QBError carrying code.
func requireQBCode(t *testing.T, err error, code qberrors.ErrorCode) {
	t.Helper()
	var qbErr *qberrors.QBError
	require.True(t, stderrors.As(err, &qbErr), "expected a *errors.QBError, got %T: %v", err, err)
	assert.Equal(t, code, qbErr.Code, "error: %v", err)
}

func guardTestKeyOf(entityType string, id uint64) ([]byte, error) {
	return []byte(entityType + "/" + strconv.FormatUint(id, 10)), nil
}

func buildGuardTestCompares(t *testing.T, cmp *CompareCondition) []qrdbtransport.Compare {
	t.Helper()
	txn, err := buildQRDBTransaction(&TransactionRequest{Compare: []*CompareCondition{cmp}}, guardTestKeyOf)
	require.NoError(t, err)
	return txn.Compares
}

// TestBuildQRDBTransaction_VersionCompareGetsExistenceGuard covers
// "version <= 1" on an absent key: qrdb gives it version 0, which satisfies
// the version compare alone, so the guard "version > 0" on the same key must
// sit next to it for the transaction to take the failure branch.
func TestBuildQRDBTransaction_VersionCompareGetsExistenceGuard(t *testing.T) {
	compares := buildGuardTestCompares(t, &CompareCondition{
		EntityType: "user", ID: 1, Target: CompareTargetVersion, Operator: CompareOperatorLessEqual, Version: 1,
	})

	require.Len(t, compares, 2)
	key := []byte("user/1")
	assert.Equal(t, qrdbtransport.Compare{Key: key, Target: qrdbtransport.CompareVersion, Result: qrdbtransport.CompareLess, Version: 2}, compares[0])
	assert.Equal(t, qrdbtransport.Compare{Key: key, Target: qrdbtransport.CompareVersion, Result: qrdbtransport.CompareGreater, Version: 0}, compares[1])
}

func TestBuildQRDBTransaction_ValueCompareGetsExistenceGuard(t *testing.T) {
	compares := buildGuardTestCompares(t, &CompareCondition{
		EntityType: "user", ID: 2, Target: CompareTargetValue, Operator: CompareOperatorNotEqual, Value: []byte("x"),
	})

	require.Len(t, compares, 2)
	key := []byte("user/2")
	assert.Equal(t, qrdbtransport.CompareValue, compares[0].Target)
	assert.Equal(t, key, compares[0].Key)
	assert.Equal(t, qrdbtransport.Compare{Key: key, Target: qrdbtransport.CompareVersion, Result: qrdbtransport.CompareGreater, Version: 0}, compares[1])
}

func TestBuildQRDBTransaction_ExistsCompareHasNoGuard(t *testing.T) {
	for _, op := range []CompareOperator{CompareOperatorEqual, CompareOperatorNotEqual} {
		compares := buildGuardTestCompares(t, &CompareCondition{
			EntityType: "user", ID: 3, Target: CompareTargetExists, Operator: op,
		})
		assert.Len(t, compares, 1, "operator %v", op)
	}
}

// TestQRDBCompare_VersionAtMaxInt64 covers the int64 bound of qrdb's version:
// MaxInt64 translates for every operator (LessEqual becomes "the key
// exists", version > 0), and MaxInt64+1 is refused with invalid input.
func TestQRDBCompare_VersionAtMaxInt64(t *testing.T) {
	cases := []struct {
		op      CompareOperator
		result  qrdbtransport.CompareResult
		version int64
	}{
		{CompareOperatorEqual, qrdbtransport.CompareEqual, math.MaxInt64},
		{CompareOperatorNotEqual, qrdbtransport.CompareNotEqual, math.MaxInt64},
		{CompareOperatorGreater, qrdbtransport.CompareGreater, math.MaxInt64},
		{CompareOperatorLess, qrdbtransport.CompareLess, math.MaxInt64},
		{CompareOperatorGreaterEqual, qrdbtransport.CompareGreater, math.MaxInt64 - 1},
		{CompareOperatorLessEqual, qrdbtransport.CompareGreater, 0},
	}
	key := []byte("user/4")
	for _, tc := range cases {
		got, err := qrdbCompare(&CompareCondition{
			EntityType: "user", ID: 4, Target: CompareTargetVersion, Operator: tc.op, Version: math.MaxInt64,
		}, guardTestKeyOf)
		require.NoError(t, err, "operator %v", tc.op)
		assert.Equal(t, qrdbtransport.Compare{Key: key, Target: qrdbtransport.CompareVersion, Result: tc.result, Version: tc.version}, got, "operator %v", tc.op)

		_, err = qrdbCompare(&CompareCondition{
			EntityType: "user", ID: 4, Target: CompareTargetVersion, Operator: tc.op, Version: uint64(math.MaxInt64) + 1,
		}, guardTestKeyOf)
		// qrdbCompare refuses with the invalid-input error that
		// Transaction reports as ErrInvalidInput.
		var invalid *api.InvalidInputError
		require.True(t, stderrors.As(err, &invalid), "operator %v: expected *api.InvalidInputError, got %T: %v", tc.op, err, err)
	}
}
