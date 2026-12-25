package iam

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// writeUnauthorizedDeletion stores a pending, expired deletion request for
// a fresh user straight through the storage, without the authorization
// record RequestDeletion writes: a request filed before the record existed,
// or written by any other path.
func writeUnauthorizedDeletion(t *testing.T, manager *GDPRManager, tenantID string, userID uint64) *DataDeletionRequest {
	t.Helper()

	createTestUser(t, manager.deps.UserStorage, tenantID, userID)
	request, err := manager.deps.DeletionStorage.CreateDeletionRequest(context.Background(), CreateDeletionRequestOptions{
		UserID:          userID,
		TenantID:        tenantID,
		RequestedBy:     userID,
		GracePeriodDays: 1,
	})
	require.NoError(t, err)
	require.Nil(t, request.Authorization)
	endGracePeriod(t, manager, request)
	return request
}

func assertUserPresent(t *testing.T, manager *GDPRManager, tenantID string, userID uint64) {
	t.Helper()
	_, err := manager.deps.UserStorage.GetUser(context.Background(), tenantID, userID)
	require.NoError(t, err, "the user must not be erased")
}

func TestProcessDeletion_RefusedWithoutAuthorizationRecord(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request := writeUnauthorizedDeletion(t, manager, "tenant-a", 301)

	_, err := manager.ProcessDeletion(ctx, request.ID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDeletionNotAuthorized), "err = %v, want ErrDeletionNotAuthorized", err)
	assertUserPresent(t, manager, "tenant-a", 301)

	stored, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
	require.NoError(t, err)
	assert.Equal(t, DeletionStatusFailed, stored.Status)
	assert.Contains(t, stored.ErrorMessage, "authorization record")
	assert.NotNil(t, stored.CompletedAt)

	report, err := manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 0, report.Processed)
	assertUserPresent(t, manager, "tenant-a", 301)

	// A sweep-only run refuses a second such request and counts it failed.
	second := writeUnauthorizedDeletion(t, manager, "tenant-a", 302)
	report, err = manager.ProcessExpiredDeletions(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, ExpiredDeletionReport{Processed: 0, Failed: 1}, report)
	assertUserPresent(t, manager, "tenant-a", 302)
	assert.Equal(t, DeletionStatusFailed, deletionStatus(t, manager, second.ID))
}

func TestProcessDeletion_RefusedWhenRecordDoesNotMatch(t *testing.T) {
	cases := []struct {
		name    string
		rewrite func(a *DeletionAuthorization)
	}{
		{name: "subject", rewrite: func(a *DeletionAuthorization) { a.SubjectUserID = 999 }},
		{name: "tenant", rewrite: func(a *DeletionAuthorization) { a.TenantID = "tenant-other" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _ := createTestGDPRManager(t)
			ctx := context.Background()

			request := requestExpiredDeletion(t, manager, "tenant-a", 401)
			stored, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
			require.NoError(t, err)
			require.NotNil(t, stored.Authorization)
			tc.rewrite(stored.Authorization)
			require.NoError(t, manager.deps.DeletionStorage.UpdateDeletionRequest(ctx, stored))

			_, err = manager.ProcessDeletion(ctx, request.ID)
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrDeletionNotAuthorized), "err = %v, want ErrDeletionNotAuthorized", err)
			assertUserPresent(t, manager, "tenant-a", 401)
		})
	}
}

// readFailingDeletionStorage fails every GetDeletionRequest and counts the
// conditional writes that reach it.
type readFailingDeletionStorage struct {
	DeletionStorage

	mu     sync.Mutex
	writes int
}

func (s *readFailingDeletionStorage) GetDeletionRequest(context.Context, string) (*DataDeletionRequest, error) {
	return nil, errors.New("injected read failure")
}

func (s *readFailingDeletionStorage) UpdateDeletionRequestIf(ctx context.Context, req *DataDeletionRequest, cond func(*DataDeletionRequest) bool) (bool, error) {
	s.mu.Lock()
	s.writes++
	s.mu.Unlock()
	return s.DeletionStorage.UpdateDeletionRequestIf(ctx, req, cond)
}

func TestProcessDeletion_RefusedWhenRecordReadFails(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request := requestExpiredDeletion(t, manager, "tenant-a", 501)
	failing := &readFailingDeletionStorage{DeletionStorage: manager.deps.DeletionStorage}
	manager.deps.DeletionStorage = failing

	_, err := manager.ProcessDeletion(ctx, request.ID)
	require.Error(t, err)
	assertUserPresent(t, manager, "tenant-a", 501)
	failing.mu.Lock()
	defer failing.mu.Unlock()
	assert.Equal(t, 0, failing.writes, "no write may follow a failed read")
}

func TestProcessDeletion_ProceedsWithAuthorizationRecord(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	ctx := context.Background()

	request := requestExpiredDeletion(t, manager, "tenant-a", 601)
	stored, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, request.ID)
	require.NoError(t, err)
	require.NotNil(t, stored.Authorization)
	assert.Equal(t, uint64(601), stored.Authorization.SubjectUserID)
	assert.Equal(t, "tenant-a", stored.Authorization.TenantID)
	assert.Equal(t, uint64(601), stored.Authorization.RequestedBy)
	assert.Equal(t, "self", stored.Authorization.Grant)
	assert.False(t, stored.Authorization.RecordedAt.IsZero())

	createTestUser(t, manager.deps.UserStorage, "tenant-a", 602)
	byAdmin, err := manager.RequestDeletion(withDeletionGrant(ctx), "tenant-a", 602, 700, "", nil, nil, 1)
	require.NoError(t, err)
	storedAdmin, err := manager.deps.DeletionStorage.GetDeletionRequest(ctx, byAdmin.ID)
	require.NoError(t, err)
	require.NotNil(t, storedAdmin.Authorization)
	assert.Equal(t, uint64(700), storedAdmin.Authorization.RequestedBy)
	assert.Equal(t, "tenants:delete", storedAdmin.Authorization.Grant)

	_, err = manager.ProcessDeletion(ctx, request.ID)
	require.NoError(t, err)
	_, err = manager.deps.UserStorage.GetUser(ctx, "tenant-a", 601)
	require.Error(t, err, "the user must be erased")
}

// withDeletionGrant binds a decider that grants every further permission, as
// a transport does for a caller holding tenants:delete.
func withDeletionGrant(ctx context.Context) context.Context {
	return WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return nil })
}

// assertNoDeletionStored fails when any deletion request is stored for the
// user.
func assertNoDeletionStored(t *testing.T, manager *GDPRManager, tenantID string, userID uint64) {
	t.Helper()
	stored, err := manager.deps.DeletionStorage.ListDeletionRequests(context.Background(), ListDeletionRequestsOptions{
		UserID:   userID,
		TenantID: tenantID,
	})
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused request must store nothing")
}

func TestRequestDeletion_OtherUserWithoutDeciderIsRefused(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	createTestUser(t, manager.deps.UserStorage, "tenant-a", 801)

	_, err := manager.RequestDeletion(context.Background(), "tenant-a", 801, 900, "", nil, nil, 1)
	require.Error(t, err)
	var qbErr *dberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, dberrors.ErrForbidden, qbErr.Code)
	var grantErr *DeletionGrantError
	require.ErrorAs(t, err, &grantErr)
	assert.Equal(t, uint64(801), grantErr.SubjectUserID)
	var undecidable *CallerGrantUndecidableError
	require.ErrorAs(t, err, &undecidable)
	assert.Equal(t, "tenants:delete", undecidable.Permission)
	assertNoDeletionStored(t, manager, "tenant-a", 801)
}

func TestRequestDeletion_OtherUserDecidesTenantsDelete(t *testing.T) {
	denied := errors.New("denied")
	for _, tc := range []struct {
		name    string
		verdict error
	}{
		{name: "denied", verdict: denied},
		{name: "granted", verdict: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, _ := createTestGDPRManager(t)
			createTestUser(t, manager.deps.UserStorage, "tenant-a", 802)
			var asked []string
			ctx := WithCallerGrantDecider(context.Background(), func(_ context.Context, resource, action string) error {
				asked = append(asked, resource+":"+action)
				return tc.verdict
			})

			request, err := manager.RequestDeletion(ctx, "tenant-a", 802, 900, "", nil, nil, 1)
			assert.Equal(t, []string{"tenants:delete"}, asked)
			if tc.verdict != nil {
				require.ErrorIs(t, err, denied)
				assertNoDeletionStored(t, manager, "tenant-a", 802)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, request.Authorization)
			assert.Equal(t, DeletionGrantTenantsDelete, request.Authorization.Grant)
		})
	}
}

func TestRequestDeletion_SelfNeedsNoGrant(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	createTestUser(t, manager.deps.UserStorage, "tenant-a", 803)
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "803", TenantID: "tenant-a"})

	request, err := manager.RequestDeletion(ctx, "tenant-a", 803, 803, "", nil, nil, 1)
	require.NoError(t, err)
	require.NotNil(t, request.Authorization)
	assert.Equal(t, DeletionGrantSelf, request.Authorization.Grant)
}

// A caller of tenant B naming its own account ID in tenant A is not the
// subject of that request: the request takes tenants:delete in tenant A.
func TestRequestDeletion_SameIDInOtherTenantIsNotSelf(t *testing.T) {
	manager, _ := createTestGDPRManager(t)
	createTestUser(t, manager.deps.UserStorage, "tenant-a", 804)
	fromB := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "804", TenantID: "tenant-b"})

	_, err := manager.RequestDeletion(fromB, "tenant-a", 804, 804, "", nil, nil, 1)
	var grantErr *DeletionGrantError
	require.ErrorAs(t, err, &grantErr)
	assertNoDeletionStored(t, manager, "tenant-a", 804)

	request, err := manager.RequestDeletion(withDeletionGrant(fromB), "tenant-a", 804, 804, "", nil, nil, 1)
	require.NoError(t, err)
	require.NotNil(t, request.Authorization)
	assert.Equal(t, DeletionGrantTenantsDelete, request.Authorization.Grant)

	endGracePeriod(t, manager, request)
	_, err = manager.ProcessDeletion(context.Background(), request.ID)
	require.NoError(t, err, "a tenants:delete record authorizes the erasure")
	_, err = manager.deps.UserStorage.GetUser(context.Background(), "tenant-a", 804)
	require.Error(t, err, "the user must be erased")
}
