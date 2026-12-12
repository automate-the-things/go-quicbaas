//go:build rest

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

package rest

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// A tenant that existed before the request is never removed by a failed
// finish: whether its create reports the tenant already exists (409) or fails
// otherwise (500), the finish did not create the tenant, so the tenant and the
// account in it are left exactly as they were.
func TestRegisterSelfFinish_PreExistingTenantSurvivesFailedFinish(t *testing.T) {
	for _, tc := range []struct {
		name      string
		createErr error
		want      int
	}{
		{
			name: "already exists",
			createErr: &dberrors.QBError{
				Code: dberrors.ErrAlreadyExists,
				Op:   "iam.CreateTenant",
				Err:  &iam.IAMMessageError{Message: "tenant already exists: " + adoptionTenant},
			},
			want: http.StatusConflict,
		},
		{
			name:      "create failed",
			createErr: errors.New("tenant storage unavailable"),
			want:      http.StatusInternalServerError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			handler, store := adoptionFixture(t, []string{"abc"}, tc.createErr, nil)
			sessionID := selfRegBegin(t, handler, "Acme Inc", adoptionEmail)

			// The tenant and its account exist before the finish runs.
			hooked := handler.server.service.(*selfRegHookService).hooked
			_, err := hooked.testTenantManager.CreateTenant(ctx, iam.CreateTenantOptions{ID: adoptionTenant, Name: "Acme Inc"})
			require.NoError(t, err)
			_, err = store.CreateUser(ctx, adoptionTenant, iam.CreateUserOptions{
				Email:     adoptionEmail,
				Username:  deriveHandle(adoptionEmail),
				Name:      "Existing",
				Lifecycle: iam.LifecycleActive,
			})
			require.NoError(t, err)

			w := selfRegFinish(t, handler, sessionID)
			require.Equal(t, tc.want, w.Code, "finish body: %s", w.Body.String())

			_, err = hooked.GetTenant(ctx, adoptionTenant)
			require.NoError(t, err, "a failed finish deleted a tenant that existed before it")
			u, roles := storedRegistrant(t, store)
			assert.Equal(t, "Existing", u.Name, "the existing account was changed")
			assert.Empty(t, roles, "no role granted")
		})
	}
}

// A provisioning failure other than the adoption-conflict 409, here the
// registrant's email lookup losing leadership, rolls back the tenant this
// finish created, so no orphan tenant is left and a retry can take the name.
func TestRegisterSelfFinish_NonConflictProvisioningFailureRemovesCreatedTenant(t *testing.T) {
	armed := &atomic.Bool{}
	handler := setupSelfRegHandlerWithUserStorage(t, selfRegKeyspaceConfig(), func(inner iam.UserStorage) iam.UserStorage {
		return &leaderLossEmailLookupStorage{UserStorage: inner, armed: armed}
	})
	sessionID := selfRegBegin(t, handler, "Acme Inc", "alice@acme.example")
	armed.Store(true)

	w := selfRegFinish(t, handler, sessionID)
	require.Equal(t, http.StatusInternalServerError, w.Code, "finish body: %s", w.Body.String())
	armed.Store(false)

	ctx := context.Background()
	tenants, err := handler.getTenantManager(ctx)
	require.NoError(t, err)
	_, err = tenants.GetTenant(ctx, "acme-inc")
	assert.Error(t, err, "a non-409 provisioning failure left its new tenant behind")
}
