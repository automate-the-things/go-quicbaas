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

package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// newKeyUseCrypto returns a crypto service that records key use with logger,
// and a context for an authenticated caller who owns the key "any-key".
func newKeyUseCrypto(t *testing.T, logger KeyUseLogger) (*cryptoService, context.Context) {
	t.Helper()
	kmsManager := newMockKMSManager()
	kmsSvc := newKMSService(kmsManager, nil)
	kmsSvc.kvStore = newMockKVStore()
	WithKMSAuthzEnabled(true)(kmsSvc)
	WithKeyUseLogger(logger)(kmsSvc)

	svc := newCryptoService(newMockCryptoManager(), kmsManager, nil, NewAEADSafetyTracker())
	svc.kmsSvc = kmsSvc
	svc.authzEnabled = true

	ctx := subjectCtx(authenticatedSubject("user-1", "alice"))
	scoped, err := scopeKeyID(ctx, "any-key")
	require.NoError(t, err)
	kmsManager.keys[scoped] = &mockKeyData{keyID: scoped, algorithm: "AES-256-GCM", version: 1, status: "enabled", createdAt: time.Now()}
	return svc, ctx
}

// TestCryptoService_KeyUse_ProductionLogger reads each use back from the
// production audit logger.
func TestCryptoService_KeyUse_ProductionLogger(t *testing.T) {
	logger := iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(100))
	svc, ctx := newKeyUseCrypto(t, logger)
	const secret = "a-plaintext-to-look-for"

	_, err := svc.Encrypt(ctx, &EncryptRequest{KeyID: "any-key", Plaintext: []byte(secret)})
	require.NoError(t, err)
	_, err = svc.Sign(ctx, &SignRequest{KeyID: "any-key", Message: []byte(secret)})
	require.NoError(t, err)
	_, err = svc.GenerateHMAC(ctx, &HMACRequest{KeyID: "any-key", Message: []byte(secret)})
	require.NoError(t, err)
	_, err = svc.Encrypt(systemTenantCtx(), &EncryptRequest{KeyID: "any-key", Plaintext: []byte(secret)})
	require.Error(t, err)

	events, _, err := logger.Query(ctx, &iam.AuditFilter{Limit: 100})
	require.NoError(t, err)
	var got []string
	for _, e := range events {
		actor := ""
		if e.Actor != nil {
			actor = e.Actor.UserID
		}
		got = append(got, fmt.Sprintf("%s %s %s v%v %s", actor, e.Action, e.Resource.ID, e.Details[iam.KeyUseDetailKeyVersion], e.Outcome))
		assert.NotContains(t, fmt.Sprintf("%+v %+v", e, e.Details), secret)
	}
	assert.ElementsMatch(t, []string{
		"user-1 encrypt any-key v1 success",
		"user-1 sign any-key v1 success",
		"user-1 generate_mac any-key v1 success",
		" encrypt any-key v1 denied",
	}, got)
}

type failingKeyUseLogger struct{ calls int }

func (l *failingKeyUseLogger) LogKeyUse(context.Context, iam.KeyUse) error {
	l.calls++
	return stderrors.New("disk full")
}

func TestCryptoService_KeyUse_WriteFailureDoesNotFailTheOperation(t *testing.T) {
	logger := &failingKeyUseLogger{}
	svc, ctx := newKeyUseCrypto(t, logger)

	resp, err := svc.Encrypt(ctx, &EncryptRequest{KeyID: "any-key", Plaintext: []byte("hello")})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, 1, logger.calls)
}

func TestIsKeyUseRefusal(t *testing.T) {
	forbidden := NewError(errors.ErrForbidden, "op", "no")
	assert.True(t, isKeyUseRefusal(forbidden))
	assert.True(t, isKeyUseRefusal(WrapError(forbidden, errors.ErrInternal, "op", "outer")))
	assert.True(t, isKeyUseRefusal(api.NewKeyDisabledError("op", "k")))
	assert.False(t, isKeyUseRefusal(NewError(errors.ErrInvalidInput, "op", "bad")))
	assert.False(t, isKeyUseRefusal(nil))
}
