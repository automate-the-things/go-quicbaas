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

package iam

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A token revoked before records were scoped by tenant still sits under the
// global key. It stays revoked for its own tenant, and another tenant's
// lookup never reads it.
func TestIsTokenRevoked_HonorsLegacyGlobalRow(t *testing.T) {
	s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	owner := tenantctx.WithTenant(context.Background(), "tenant-a")
	other := tenantctx.WithTenant(context.Background(), "tenant-b")

	legacy := Token{
		JTI:       "legacy-jti",
		TenantID:  "tenant-a",
		TokenType: TokenTypeRefresh,
		Revoked:   true,
		Expires:   time.Now().Add(time.Hour),
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := s.put(owner, legacyTokenKey(legacy.JTI), data); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}

	revoked, err := s.IsTokenRevoked(owner, legacy.JTI)
	if err != nil {
		t.Fatalf("IsTokenRevoked: %v", err)
	}
	if !revoked {
		t.Fatal("a revoked, unexpired token under the legacy global key reads as not revoked")
	}

	if _, err := s.GetToken(other, legacy.JTI); !dberrors.IsNotFound(err) {
		t.Fatalf("GetToken from another tenant = %v, want not found", err)
	}
	if revoked, err := s.IsTokenRevoked(other, legacy.JTI); err != nil || revoked {
		t.Fatalf("IsTokenRevoked from another tenant = %v, %v; the legacy row of another tenant must not answer", revoked, err)
	}

	if revoked, err := s.IsTokenRevoked(owner, "absent-jti"); err != nil || revoked {
		t.Fatalf("IsTokenRevoked of an absent token = %v, %v, want false, nil", revoked, err)
	}
}
