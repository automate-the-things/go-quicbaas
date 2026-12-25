//go:build rest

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

package rest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// pivLookupStorage is a user storage whose PIV thumbprint lookup is answered by
// a function, so a test can make each lookup fail in its own way.
type pivLookupStorage struct {
	iam.UserStorage
	lookup func(thumbprint string) (*iam.User, error)
}

func (s *pivLookupStorage) GetUserByPIVThumbprint(_ context.Context, thumbprint string) (*iam.User, error) {
	return s.lookup(thumbprint)
}

// newPIVLookupStore builds an identity store whose PIV thumbprint lookup is
// answered by lookup.
func newPIVLookupStore(lookup func(thumbprint string) (*iam.User, error)) *iam.IdentityStore {
	memStorage := iam.NewMemoryStorage()
	return iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: &pivLookupStorage{UserStorage: memStorage, lookup: lookup},
		RoleStorage: memStorage,
		Tenants:     &testTenantManager{storage: memStorage},
	})
}

// A lookup that failed answers 503, and a certificate that matches no user
// answers 401: an outage must not read as a bad credential. Neither issues a
// token, and the cause of an outage reaches the audit record only.
func TestPIVLogin_LookupOutcomes(t *testing.T) {
	const outageText = "user index node 7 is down"
	outage := errors.New(outageText)

	tests := []struct {
		name       string
		spkiErr    error
		legacyErr  error
		wantOutage bool
	}{
		{name: "both lookups fail", spkiErr: outage, legacyErr: outage, wantOutage: true},
		{name: "first fails, second finds no user", spkiErr: outage, legacyErr: iam.ErrUserNotFound, wantOutage: true},
		{name: "first finds no user, second fails", spkiErr: iam.ErrUserNotFound, legacyErr: outage, wantOutage: true},
		{name: "no user", spkiErr: iam.ErrUserNotFound, legacyErr: iam.ErrUserNotFound},
		{name: "no tenant", spkiErr: iam.ErrTenantNotFound, legacyErr: iam.ErrTenantNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ca, caKey := pivLoginTestCA(t, "PIV Root CA")
			leaf := pivSpiffeLeaf(t, ca, caKey, "tenant-piv")
			handler, audit, cleanup := setupPIVFullHandler(t, leaf, "tenant-piv", false)
			defer cleanup()

			spkiThumbprint := qrdbsdk.ComputeSPKIThumbprint(leaf)
			legacyDigest := sha256.Sum256(leaf.Raw)
			legacyThumbprint := hex.EncodeToString(legacyDigest[:])

			var lookedUp []string
			svc, ok := handler.server.service.(*pivFullMockService)
			require.True(t, ok, "service is %T", handler.server.service)
			svc.store = newPIVLookupStore(func(thumbprint string) (*iam.User, error) {
				lookedUp = append(lookedUp, thumbprint)
				if thumbprint == spkiThumbprint {
					return nil, tt.spkiErr
				}
				return nil, tt.legacyErr
			})

			w := httptest.NewRecorder()
			handler.PIVLogin(w, pivRequestWithSpiffe(leaf))
			body := w.Body.String()

			assert.Equal(t, []string{spkiThumbprint, legacyThumbprint}, lookedUp)
			assert.NotContains(t, body, "access_token")
			require.Len(t, audit.events, 1)
			event := audit.events[0]
			assert.Equal(t, "auth.login.piv.failure", event.Action)
			assert.Equal(t, iam.AuditOutcomeFailure, event.Outcome)

			if !tt.wantOutage {
				require.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", body)
				assert.Contains(t, body, "no user found")
				return
			}
			require.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", body)
			assert.Contains(t, body, ErrTemporarilyUnavailable)
			assert.NotContains(t, body, outageText)
			assert.Equal(t, ErrTemporarilyUnavailable, event.Details["error_code"])
			assert.Contains(t, event.Details["error_message"], outageText)
		})
	}
}

// A user found by the second lookup still logs in when the first one failed.
func TestLookupPIVUser_SecondLookupFindsTheUser(t *testing.T) {
	want := &iam.User{ID: 78, TenantID: "tenant-piv"}
	store := newPIVLookupStore(func(thumbprint string) (*iam.User, error) {
		if thumbprint == "first" {
			return nil, errors.New("user index is down")
		}
		return want, nil
	})

	user, err := lookupPIVUser(context.Background(), store, "first", "second")

	require.NoError(t, err)
	assert.Same(t, want, user)
}
