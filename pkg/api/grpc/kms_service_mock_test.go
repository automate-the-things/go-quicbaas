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

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// mockKMSService implements service.KMSService for testing DEK operations.
type mockKMSService struct {
	createDEKFunc      func(ctx context.Context, req *service.CreateDEKRequest) (*service.CreateDEKResponse, error)
	getDEKFunc         func(ctx context.Context, req *service.GetDEKRequest) (*service.GetDEKResponse, error)
	listDEKsFunc       func(ctx context.Context, req *service.ListDEKsRequest) (*service.ListDEKsResponse, error)
	rotateDEKFunc      func(ctx context.Context, req *service.RotateDEKRequest) (*service.RotateDEKResponse, error)
	deleteDEKFunc      func(ctx context.Context, req *service.DeleteDEKRequest) (*service.DeleteDEKResponse, error)
	getDEKStatusFunc   func(ctx context.Context, req *service.GetDEKStatusRequest) (*service.GetDEKStatusResponse, error)
	setDefaultDEKFunc  func(ctx context.Context, req *service.SetDefaultDEKRequest) (*service.SetDefaultDEKResponse, error)
	setDEKSafetyFunc   func(ctx context.Context, req *service.SetDEKSafetyRequest) (*service.SetDEKSafetyResponse, error)
	clearDEKSafetyFunc func(ctx context.Context, req *service.ClearDEKSafetyRequest) (*service.ClearDEKSafetyResponse, error)
}

func (m *mockKMSService) CreateDEK(ctx context.Context, req *service.CreateDEKRequest) (*service.CreateDEKResponse, error) {
	if m.createDEKFunc != nil {
		return m.createDEKFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) GetDEK(ctx context.Context, req *service.GetDEKRequest) (*service.GetDEKResponse, error) {
	if m.getDEKFunc != nil {
		return m.getDEKFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) ListDEKs(ctx context.Context, req *service.ListDEKsRequest) (*service.ListDEKsResponse, error) {
	if m.listDEKsFunc != nil {
		return m.listDEKsFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) RotateDEK(ctx context.Context, req *service.RotateDEKRequest) (*service.RotateDEKResponse, error) {
	if m.rotateDEKFunc != nil {
		return m.rotateDEKFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) DeleteDEK(ctx context.Context, req *service.DeleteDEKRequest) (*service.DeleteDEKResponse, error) {
	if m.deleteDEKFunc != nil {
		return m.deleteDEKFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) GetDEKStatus(ctx context.Context, req *service.GetDEKStatusRequest) (*service.GetDEKStatusResponse, error) {
	if m.getDEKStatusFunc != nil {
		return m.getDEKStatusFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) SetDefaultDEK(ctx context.Context, req *service.SetDefaultDEKRequest) (*service.SetDefaultDEKResponse, error) {
	if m.setDefaultDEKFunc != nil {
		return m.setDefaultDEKFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) SetDEKSafety(ctx context.Context, req *service.SetDEKSafetyRequest) (*service.SetDEKSafetyResponse, error) {
	if m.setDEKSafetyFunc != nil {
		return m.setDEKSafetyFunc(ctx, req)
	}
	return nil, nil
}

func (m *mockKMSService) ClearDEKSafety(ctx context.Context, req *service.ClearDEKSafetyRequest) (*service.ClearDEKSafetyResponse, error) {
	if m.clearDEKSafetyFunc != nil {
		return m.clearDEKSafetyFunc(ctx, req)
	}
	return nil, nil
}

// Stub implementations for other KMSService methods
func (m *mockKMSService) GetSupportedAlgorithms(ctx context.Context) ([]string, error) {
	return nil, nil
}
func (m *mockKMSService) GenerateKey(ctx context.Context, req *service.GenerateKeyRequest) (*service.GenerateKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) ImportKey(ctx context.Context, req *service.ImportKeyRequest) (*service.ImportKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) GetKey(ctx context.Context, req *service.GetKeyRequest) (*service.GetKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) GetPublicKey(ctx context.Context, req *service.GetPublicKeyRequest) (*service.GetPublicKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) ListKeys(ctx context.Context, req *service.ListKeysRequest) (*service.ListKeysResponse, error) {
	return nil, nil
}
func (m *mockKMSService) RotateKey(ctx context.Context, req *service.RotateKeyRequest) (*service.RotateKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) RevokeKey(ctx context.Context, req *service.RevokeKeyRequest) (*service.RevokeKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) DeleteKey(ctx context.Context, req *service.DeleteKeyRequest) (*service.DeleteKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) GetKeyMetadata(ctx context.Context, req *service.GetKeyMetadataRequest) (*service.GetKeyMetadataResponse, error) {
	return nil, nil
}
func (m *mockKMSService) UpdateKeyMetadata(ctx context.Context, req *service.UpdateKeyMetadataRequest) (*service.UpdateKeyMetadataResponse, error) {
	return nil, nil
}
func (m *mockKMSService) UpdateKeyStatus(ctx context.Context, req *service.UpdateKeyStatusRequest) (*service.UpdateKeyStatusResponse, error) {
	return nil, nil
}
func (m *mockKMSService) ListKeyVersions(ctx context.Context, req *service.ListKeyVersionsRequest) (*service.ListKeyVersionsResponse, error) {
	return nil, nil
}
func (m *mockKMSService) SetKeyPolicy(ctx context.Context, req *service.SetKeyPolicyRequest) (*service.SetKeyPolicyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) GetKeyPolicy(ctx context.Context, req *service.GetKeyPolicyRequest) (*service.GetKeyPolicyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) DeleteKeyPolicy(ctx context.Context, req *service.DeleteKeyPolicyRequest) (*service.DeleteKeyPolicyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) StartReencryption(ctx context.Context, req *service.StartReencryptionRequest) (*service.StartReencryptionResponse, error) {
	return nil, nil
}
func (m *mockKMSService) GetReencryptionProgress(ctx context.Context, req *service.GetReencryptionProgressRequest) (*service.GetReencryptionProgressResponse, error) {
	return nil, nil
}
func (m *mockKMSService) BackendStatus(ctx context.Context) (*service.BackendStatusResponse, error) {
	return nil, nil
}
func (m *mockKMSService) BackendTest(ctx context.Context) (*service.BackendTestResponse, error) {
	return nil, nil
}
func (m *mockKMSService) ExportKey(ctx context.Context, req *service.ExportKeyRequest) (*service.ExportKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) UnwrapKey(ctx context.Context, req *service.UnwrapKeyRequest) (*service.UnwrapKeyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) SetKeySafety(ctx context.Context, req *service.SetKeySafetyRequest) (*service.SetKeySafetyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) ClearKeySafety(ctx context.Context, req *service.ClearKeySafetyRequest) (*service.ClearKeySafetyResponse, error) {
	return nil, nil
}
func (m *mockKMSService) SafetyCheck(ctx context.Context, req *service.SafetyCheckRequest) (*service.SafetyCheckResponse, error) {
	return nil, nil
}
func (m *mockKMSService) SafetyReport(ctx context.Context, req *service.SafetyReportRequest) (*service.SafetyReportResponse, error) {
	return nil, nil
}

func (m *mockKMSService) SetDefaultKey(ctx context.Context, req *service.SetDefaultKeyRequest) (*service.SetDefaultKeyResponse, error) {
	return nil, nil
}

func (m *mockKMSService) SetKeyRotationPolicy(ctx context.Context, req *service.SetKeyRotationPolicyRequest) (*service.SetKeyRotationPolicyResponse, error) {
	return nil, nil
}

func (m *mockKMSService) GetKeyRotationPolicy(ctx context.Context, req *service.GetKeyRotationPolicyRequest) (*service.GetKeyRotationPolicyResponse, error) {
	return nil, nil
}

func (m *mockKMSService) DeleteKeyRotationPolicy(ctx context.Context, req *service.DeleteKeyRotationPolicyRequest) (*service.DeleteKeyRotationPolicyResponse, error) {
	return nil, nil
}

// Ensure mockKMSService implements service.KMSService
var _ service.KMSService = (*mockKMSService)(nil)
