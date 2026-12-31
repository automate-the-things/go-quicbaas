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
	"encoding/json"
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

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

// TestCryptoService_KeyUse_EveryOperation runs each data operation as an
// allowed caller and as one without credentials, and reads its key-use
// records back from the production audit logger.
func TestCryptoService_KeyUse_EveryOperation(t *testing.T) {
	seal := func(t *testing.T, version string) []byte {
		t.Helper()
		ciphertext, err := json.Marshal(xkmssdk.EncryptedData{
			Ciphertext: []byte("sealed"),
			Metadata:   map[string][]byte{"kv": []byte(version)},
		})
		require.NoError(t, err)
		return ciphertext
	}
	v1, v2 := seal(t, "1"), seal(t, "2")
	message := []byte("hello")
	attrs := &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM}

	tests := map[string]struct {
		run func(ctx context.Context, svc *cryptoService) error
		// allowed and refused are the "operation version" pairs recorded.
		allowed, refused []string
	}{
		"Encrypt": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.Encrypt(ctx, &EncryptRequest{KeyID: "any-key", Plaintext: message})
			return err
		}, []string{"encrypt 2"}, []string{"encrypt 2"}},
		"Decrypt": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.Decrypt(ctx, &DecryptRequest{KeyID: "any-key", Ciphertext: v1})
			return err
		}, []string{"decrypt 1"}, []string{"decrypt 1"}},
		"Rewrap": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.Rewrap(ctx, &RewrapRequest{KeyID: "any-key", Ciphertext: v1})
			return err
		}, []string{"decrypt 1", "encrypt 2"}, []string{"decrypt 1"}},
		"EncryptBatch": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.EncryptBatch(ctx, &EncryptBatchRequest{KeyID: "any-key", Items: []BatchEncryptItem{{Plaintext: message}, {Plaintext: message}}})
			return err
		}, []string{"encrypt 2"}, []string{"encrypt 2"}},
		"DecryptBatch": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.DecryptBatch(ctx, &DecryptBatchRequest{KeyID: "any-key", Items: []BatchDecryptItem{{Ciphertext: v1}, {Ciphertext: v2}, {Ciphertext: v1}}})
			return err
		}, []string{"decrypt 1", "decrypt 2"}, []string{"decrypt 1", "decrypt 2"}},
		"GenerateDataKey": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.GenerateDataKey(ctx, &GenerateDataKeyRequest{KeyID: "any-key", KeyAttributes: attrs})
			return err
		}, []string{"generate_data_key 2"}, []string{"generate_data_key 2"}},
		"GenerateWrappedDataKey": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.GenerateWrappedDataKey(ctx, &GenerateWrappedDataKeyRequest{KeyID: "any-key", KeyAttributes: attrs})
			return err
		}, []string{"generate_data_key 2"}, []string{"generate_data_key 2"}},
		"Sign": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.Sign(ctx, &SignRequest{KeyID: "any-key", Message: message})
			return err
		}, []string{"sign 1"}, []string{"sign 1"}},
		"Verify": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.Verify(ctx, &VerifyRequest{KeyID: "any-key", Message: message, Signature: []byte("sig:hello")})
			return err
		}, []string{"verify 1"}, []string{"verify 1"}},
		"GenerateHMAC": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.GenerateHMAC(ctx, &HMACRequest{KeyID: "any-key", Message: message})
			return err
		}, []string{"generate_mac 1"}, []string{"generate_mac 1"}},
		"VerifyHMAC": {func(ctx context.Context, svc *cryptoService) error {
			_, err := svc.VerifyHMAC(ctx, &VerifyHMACRequest{KeyID: "any-key", Message: message, HMAC: []byte("hmac:hello")})
			return err
		}, []string{"verify_mac 1"}, []string{"verify_mac 1"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logger := iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(100))
			svc, ctx := newKeyUseCrypto(t, logger)
			scoped, err := scopeKeyID(ctx, "any-key")
			require.NoError(t, err)
			svc.kmsManager.(*mockKMSManager).keys[scoped].version = 2
			manager := svc.cryptoManager.(*mockCryptoManager)
			manager.encryptFn = func(context.Context, string, []byte, []byte) ([]byte, error) { return v2, nil }
			manager.encryptBatchFn = func(context.Context, string, [][]byte, []byte) ([][]byte, error) {
				return [][]byte{v2, v2}, nil
			}
			manager.rewrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) { return v2, nil }

			recorded := func(outcome iam.AuditOutcome) []string {
				events, _, err := logger.Query(ctx, &iam.AuditFilter{Limit: 100})
				require.NoError(t, err)
				var got []string
				for _, e := range events {
					if e.Outcome == outcome {
						got = append(got, fmt.Sprintf("%s %v", e.Action, e.Details[iam.KeyUseDetailKeyVersion]))
					}
				}
				return got
			}

			require.NoError(t, tc.run(ctx, svc))
			assert.ElementsMatch(t, tc.allowed, recorded(iam.AuditOutcomeSuccess))
			assert.Empty(t, recorded(iam.AuditOutcomeDenied))

			require.Error(t, tc.run(systemTenantCtx(), svc))
			assert.ElementsMatch(t, tc.refused, recorded(iam.AuditOutcomeDenied))
			assert.ElementsMatch(t, tc.allowed, recorded(iam.AuditOutcomeSuccess))
			assert.Empty(t, recorded(iam.AuditOutcomeFailure))
		})
	}
}

// TestCryptoService_KeyUse_FailureIsRecorded: an allowed use whose operation
// fails is recorded as a failure, not as a refusal.
func TestCryptoService_KeyUse_FailureIsRecorded(t *testing.T) {
	logger := &mockKeyUseAuditLogger{}
	svc, ctx := newKeyUseCrypto(t, logger)
	svc.cryptoManager.(*mockCryptoManager).signFn = func(context.Context, string, []byte, string, bool) ([]byte, error) {
		return nil, stderrors.New("backend unavailable")
	}

	_, err := svc.Sign(ctx, &SignRequest{KeyID: "any-key", Message: []byte("hello")})
	require.Error(t, err)
	require.Len(t, logger.events, 1)
	assert.Equal(t, iam.AuditOutcomeFailure, logger.events[0].Outcome)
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
