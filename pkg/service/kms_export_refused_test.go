package service

import (
	"context"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

// exportAuditRecord is one export event as the audit logger received it.
type exportAuditRecord struct {
	keyID             string
	algorithm         string
	wrappingKeyID     string
	wrappingAlgorithm string
	success           bool
}

// exportAuditRecorder keeps the whole export event, its outcome included.
type exportAuditRecorder struct {
	mockKMSAuditLogger
	records []exportAuditRecord
}

func (r *exportAuditRecorder) LogKeyExport(_ context.Context, _, _, keyID, algorithm, wrappingKeyID, wrappingAlgorithm, _ string, success bool) error {
	r.records = append(r.records, exportAuditRecord{keyID, algorithm, wrappingKeyID, wrappingAlgorithm, success})
	return nil
}

// requireExportNotImplemented requires the refusal every permitted export
// ends in: no response, the not-implemented code and a text with the reason.
func requireExportNotImplemented(t *testing.T, resp *ExportKeyResponse, err error) {
	t.Helper()
	require.Error(t, err)
	require.Nil(t, resp)
	requireQBErrorCode(t, err, qberrors.ErrNotImplemented)
	require.ErrorContains(t, err, "cannot return the wrapped material of a stored key")
}

// TestKMSService_ExportKey_RefusedOnRealKMS exports an exportable key held by
// the real KMS: the caller is told that the export is not implemented, and
// the audit record says that no key left.
func TestKMSService_ExportKey_RefusedOnRealKMS(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	_, err := manager.ImportKey(ctx, "source-key", randomAES256Key(t), "AES-256-GCM", true)
	require.NoError(t, err)
	importWrappingKey(t, manager, "wrapper-key")

	audit := &exportAuditRecorder{}
	svc := newKMSService(manager, newMockLogger())
	svc.auditLogger = audit

	resp, err := svc.ExportKey(ctx, &ExportKeyRequest{
		KeyID:             "source-key",
		WrappingKeyID:     "wrapper-key",
		WrappingAlgorithm: "AES-KW",
	})

	requireExportNotImplemented(t, resp, err)
	require.Equal(t, []exportAuditRecord{{
		keyID:             "source-key",
		algorithm:         "AES-256-GCM",
		wrappingKeyID:     "wrapper-key",
		wrappingAlgorithm: "AES-KW",
		success:           false,
	}}, audit.records)
}

// TestKMSService_ExportKey_GeneratesNoStandInMaterial proves that a refused
// export neither generates nor wraps a value in place of the key, with and
// without a requested version.
func TestKMSService_ExportKey_GeneratesNoStandInMaterial(t *testing.T) {
	for name, version := range map[string]uint64{"current version": 0, "requested version": 1} {
		t.Run(name, func(t *testing.T) {
			mgr := newMockKMSManager()
			mgr.getKeyFn = func(_ context.Context, keyID string) (interface{}, error) {
				return &kms.KeyMetadata{KeyID: keyID, Algorithm: "AES-256-GCM", Version: 2, Exportable: true, State: kms.KeyStateEnabled}, nil
			}
			var calls []string
			mgr.generateDataKeyFn = func(context.Context, *xkmssdk.KeyAttributes, int) ([]byte, []byte, error) {
				calls = append(calls, "GenerateDataKey")
				return make([]byte, 32), make([]byte, 48), nil
			}
			mgr.encryptFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
				calls = append(calls, "Encrypt")
				return []byte("wrapped"), nil
			}

			resp, err := newKMSService(mgr, newMockLogger()).ExportKey(systemTenantCtx(), &ExportKeyRequest{
				KeyID:             "source-key",
				Version:           version,
				WrappingKeyID:     "wrapper-key",
				WrappingAlgorithm: "AES-KW",
			})

			requireExportNotImplemented(t, resp, err)
			require.Empty(t, calls)
		})
	}
}
