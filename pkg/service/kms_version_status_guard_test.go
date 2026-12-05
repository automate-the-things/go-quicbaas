package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qbcrypto "github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// versionStatusRecordStore serves fixed version-status records; a missing
// key reads as not found.
type versionStatusRecordStore struct {
	covMockKVStore
	data map[string][]byte
}

func (s *versionStatusRecordStore) Get(_ context.Context, key string) ([]byte, error) {
	if v, ok := s.data[key]; ok {
		return v, nil
	}
	return nil, &errors.QBError{Code: errors.ErrNotFound, Op: "kv.Get"}
}

func requireStorageErr(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "got %v", err)
	require.Equal(t, errors.ErrStorage, qbErr.Code, "got %v", err)
}

// A version this node cached as enabled must read disabled once the
// replicated record says so: the signing guard never answers from the cache.
func TestGetVersionStatusChecked_StoredRecordOverridesCache(t *testing.T) {
	data, err := json.Marshal(&persistedVersionStatus{Status: string(KeyStatusDisabled), DisabledAt: time.Now().UnixNano()})
	require.NoError(t, err)
	svc := &kmsServiceImpl{kvStore: &versionStatusRecordStore{data: map[string][]byte{
		string(versionStatusKey("key-c", 2)): data,
	}}}
	svc.versionStatus.Store("key-c:2", &versionStatusInfo{Status: KeyStatusEnabled})

	status, err := svc.getVersionStatusChecked(context.Background(), "key-c", 2)
	require.NoError(t, err)
	require.Equal(t, KeyStatusDisabled, status)
}

// A stored record that carries no status fails closed.
func TestGetVersionStatusChecked_EmptyRecordFailsClosed(t *testing.T) {
	for name, raw := range map[string][]byte{"null": []byte("null"), "empty object": []byte("{}"), "empty value": {}} {
		t.Run(name, func(t *testing.T) {
			svc := &kmsServiceImpl{kvStore: &versionStatusRecordStore{data: map[string][]byte{
				string(versionStatusKey("key-e", 1)): raw,
			}}}
			_, err := svc.getVersionStatusChecked(context.Background(), "key-e", 1)
			requireStorageErr(t, err)
		})
	}
}

func TestCryptoSign_PSS_EmptyVersionStatusRecordRefused(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "pss-empty-status-record-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	req := &SignRequest{
		KeyID:         keyName,
		Message:       []byte("sign me with RSA-PSS"),
		HashAlgorithm: HashAlgSHA256,
		Padding:       SignaturePaddingPSS,
	}

	// The key may be stored under a tenant-scoped ID; answer every
	// version-status key with the same empty record.
	for name, raw := range map[string][]byte{"null": []byte("null"), "empty object": []byte("{}"), "empty value": {}} {
		t.Run(name, func(t *testing.T) {
			kmsSvc.kvStore = &anyVersionStatusStore{raw: raw}
			resp, err := cryptoSvc.Sign(ctx, req)
			require.Nil(t, resp)
			requireStorageErr(t, err)
		})
	}
}

type anyVersionStatusStore struct {
	covMockKVStore
	raw []byte
}

func (s *anyVersionStatusStore) Get(_ context.Context, _ string) ([]byte, error) {
	return s.raw, nil
}
