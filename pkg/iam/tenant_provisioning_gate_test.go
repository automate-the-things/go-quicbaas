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

package iam

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// An unfinished tenant is refused to everyone but the attempt creating it.
func TestUnfinishedTenant_Refused(t *testing.T) {
	name := "renamed"
	uses := map[string]func(context.Context, *DefaultTenantManager) error{
		"get": func(ctx context.Context, m *DefaultTenantManager) error {
			_, err := m.GetTenant(ctx, "keepid")
			return err
		},
		"update": func(ctx context.Context, m *DefaultTenantManager) error {
			_, err := m.UpdateTenant(ctx, "keepid", UpdateTenantOptions{Name: &name})
			return err
		},
		"quota": func(ctx context.Context, m *DefaultTenantManager) error {
			return m.CheckQuota(ctx, "keepid", QuotaResourceUsers)
		},
		"policy quota": func(ctx context.Context, m *DefaultTenantManager) error {
			return m.CheckPolicyQuota(ctx, "keepid", 0)
		},
		"engine quotas": func(ctx context.Context, m *DefaultTenantManager) error {
			return m.UpdateEngineQuotas(ctx, "keepid", qrdbsdk.Quotas{})
		},
		"engine entitlements": func(ctx context.Context, m *DefaultTenantManager) error {
			return m.UpdateEngineEntitlements(ctx, "keepid", qrdbsdk.Entitlements{})
		},
	}
	for use, call := range uses {
		t.Run(use, func(t *testing.T) {
			mgr, _, store := interruptedTenant(t)
			overtaken := context.WithValue(context.Background(), creationKey{}, creationOwner{"keepid", "older"})
			for _, ctx := range []context.Context{context.Background(), overtaken} {
				err := call(ctx, mgr)
				requireCode(t, err, dberrors.ErrConflict)
				var unfinished *TenantUnfinishedError
				if !errors.As(err, &unfinished) || unfinished.TenantID != "keepid" {
					t.Fatalf("error = %v, want *TenantUnfinishedError", err)
				}
			}
			owner := creationOwner{"keepid", store.tenants["keepid"].Provisioning.Attempt}
			if err := call(context.WithValue(context.Background(), creationKey{}, owner), mgr); err != nil {
				t.Fatalf("the creating attempt was refused: %v", err)
			}
		})
	}
}

// requireUnfinishedTenant wants the refusal of an unfinished tenant.
func requireUnfinishedTenant(t *testing.T, err error) {
	t.Helper()
	requireCode(t, err, dberrors.ErrConflict)
	var unfinished *TenantUnfinishedError
	if !errors.As(err, &unfinished) {
		t.Fatalf("error = %v, want *TenantUnfinishedError", err)
	}
}

// Nothing can be made in an unfinished tenant that could later sign in to it,
// and its sign-in settings are refused as well.
func TestUnfinishedTenant_RefusesMembersAndSignIn(t *testing.T) {
	mgr, _, store := interruptedTenant(t)
	identities := NewIdentityStore(IdentityStoreOptions{UserStorage: store, RoleStorage: store, Tenants: mgr})
	uses := map[string]func(context.Context) error{
		"user": func(ctx context.Context) error {
			_, err := identities.CreateUser(ctx, "keepid", CreateUserOptions{Email: "a@example.com", Username: "alice"})
			return err
		},
		"role": func(ctx context.Context) error {
			_, err := identities.CreateRole(ctx, "keepid", CreateRoleOptions{Name: "r", Permissions: []string{"kv:read"}})
			return err
		},
		"application": func(ctx context.Context) error {
			_, err := NewAppManager(store, mgr).RegisterApp(ctx, "keepid", RegisterAppOptions{
				Name: "app", RedirectURIs: []string{"https://app.example.com/cb"},
			})
			return err
		},
		"sign-in settings": func(ctx context.Context) error {
			_, err := NewTenantManagerOIDCSettings(mgr).OIDCSettingsFor(ctx, "keepid")
			return err
		},
	}
	for use, call := range uses {
		t.Run(use, func(t *testing.T) {
			requireUnfinishedTenant(t, call(context.Background()))
		})
	}
}

// Writes that no quota check covers refuse an unfinished tenant themselves.
func TestUnfinishedTenant_RefusesUncountedWrites(t *testing.T) {
	ctx := context.Background()
	mgr, _, _ := interruptedTenant(t)
	t.Run("role reconcile", func(t *testing.T) {
		client := &fakeRoleClient{recResp: &qrdbtransport.ReconcileRolesResponse{TenantID: "keepid"}}
		store := NewIdentityStore(IdentityStoreOptions{RoleStorage: NewQRDBRoleStorage(&fakeRoleResolver{client: client})})
		store.tenants = mgr
		_, err := store.ReconcileBuiltInRoles(ctx, "keepid")
		requireUnfinishedTenant(t, err)
		if _, err := store.ReconcileBuiltInRoles(ctx, "norecord"); err != nil {
			t.Fatalf("tenant without a record: %v", err)
		}
	})
	t.Run("identity provider", func(t *testing.T) {
		federation, _, _, _, store, _ := setupTestFederationManager(t)
		store.tenants = mgr
		provider := func(tenantID string) *ExternalProvider {
			return &ExternalProvider{
				ID: "idp-" + tenantID, TenantID: tenantID, Name: "idp", Type: ProviderTypeOIDC,
				ClientID: "client", ClientSecret: "secret", IssuerURL: "https://idp.example.com", Enabled: true,
			}
		}
		requireUnfinishedTenant(t, federation.RegisterProvider(ctx, provider("keepid")))
		if err := federation.RegisterProvider(ctx, provider("norecord")); err != nil {
			t.Fatalf("tenant without a record: %v", err)
		}
	})
}

func TestDecideSelfRegistrationClaim_Unfinished(t *testing.T) {
	tenant := &Tenant{ID: "keepid", Provisioning: &TenantProvisioning{Attempt: "one"}, SelfRegistration: &TenantSelfRegistration{ID: "r"}}
	_, err := decideSelfRegistrationClaim(tenant, SelfRegistrationClaim{State: SelfRegistrationFinishing, Holder: "h"})
	requireCode(t, err, dberrors.ErrConflict)
	if _, err := decideSelfRegistrationClaim(tenant, SelfRegistrationClaim{State: SelfRegistrationDiscarding, Holder: "h"}); err != nil {
		t.Fatalf("discard claim error = %v, want it allowed", err)
	}
}

// Only the state of an unfinished creation leaves the manager.
func TestUnfinishedTenant_ShowsStateOnly(t *testing.T) {
	ctx := context.Background()
	mgr, _, store := interruptedTenant(t)
	listed, err := mgr.ListTenants(ctx, ListOptions{})
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListTenants = %v (%v), want one tenant", listed, err)
	}
	record, err := TenantRecord(ctx, mgr, "keepid")
	if err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []*Tenant{listed[0], record} {
		raw, err := json.Marshal(tenant)
		if err != nil || !strings.Contains(string(raw), `"provisioning":{"state":"unfinished"}`) {
			t.Fatalf("tenant = %s (%v), want the state only", raw, err)
		}
	}
	if store.tenants["keepid"].Provisioning.Attempt == "" {
		t.Fatal("the stored record lost its attempt")
	}
	if ids, err := sweepTenantIDs(ctx, mgr); err != nil || len(ids) != 0 {
		t.Fatalf("sweepTenantIDs = %v (%v), want the unfinished tenant skipped", ids, err)
	}
}

// A retry with other settings or another registration is another request.
func TestCreateTenant_ResumeNeedsTheSameContent(t *testing.T) {
	for name, change := range map[string]func(*CreateTenantOptions){
		"settings":     func(o *CreateTenantOptions) { o.Settings = &TenantSettings{DisplayName: "other"} },
		"registration": func(o *CreateTenantOptions) { o.SelfRegistration = &TenantSelfRegistration{ID: "two"} },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			mgr, engine, store := newResumableManager()
			engine.errs["quotas"] = electionErrs()[:1]
			opts := keepOpts()
			opts.Settings = &TenantSettings{DisplayName: "first"}
			opts.SelfRegistration = &TenantSelfRegistration{ID: "one"}
			if _, err := mgr.CreateTenant(ctx, opts); !IsLeaderLoss(err) {
				t.Fatalf("CreateTenant error = %v, want a leader loss", err)
			}
			changed := opts
			change(&changed)
			_, err := mgr.CreateTenant(ctx, changed)
			requireCode(t, err, dberrors.ErrConflict)
			kept := func(tenant *Tenant) bool {
				return tenant.Settings.DisplayName == "first" && tenant.SelfRegistration != nil && tenant.SelfRegistration.ID == "one"
			}
			if stored := store.tenants["keepid"]; !kept(stored) {
				t.Fatalf("stored = %+v, want the first request's settings and registration", stored)
			}
			if _, err := mgr.CreateTenant(ctx, opts); err != nil {
				t.Fatalf("the same request error = %v, want the tenant", err)
			}
			if stored := store.tenants["keepid"]; !kept(stored) {
				t.Fatalf("stored = %+v after the retry, want the first request's settings and registration", stored)
			}
		})
	}
}

// A DELETE whose engine cleanup failed is finished by a second one.
func TestDeleteTenant_RetriesEngineCleanup(t *testing.T) {
	ctx := context.Background()
	mgr, engine, _ := newResumableManager()
	if _, err := mgr.CreateTenant(ctx, keepOpts()); err != nil {
		t.Fatal(err)
	}
	engine.errs["delete"] = []error{errors.New("store down"), errors.New("store down")}
	for range 2 {
		var cleanup *TenantEngineCleanupError
		if err := mgr.DeleteTenant(ctx, "keepid"); !errors.As(err, &cleanup) {
			t.Fatalf("DeleteTenant error = %v, want *TenantEngineCleanupError", err)
		}
	}
	if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatalf("repeated DeleteTenant error = %v", err)
	}
	if engine.live["keepid"] {
		t.Fatal("the engine tenant is still live")
	}
	if err := mgr.DeleteTenant(ctx, "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("DeleteTenant of a removed tenant error = %v, want not found", err)
	}
	if err := mgr.DeleteTenant(ctx, "neverwas"); !dberrors.IsNotFound(err) || engine.retired["neverwas"] {
		t.Fatalf("DeleteTenant of an ID that never existed error = %v, want not found", err)
	}
	engine.live[qrdbsdk.SystemTenantID] = true
	if err := mgr.DeleteTenant(ctx, qrdbsdk.SystemTenantID); err == nil || !engine.live[qrdbsdk.SystemTenantID] {
		t.Fatalf("DeleteTenant of the system tenant error = %v, want it refused", err)
	}
}

func TestUnlessGone(t *testing.T) {
	missing := NewTenantNotFoundError("keepid")
	for _, err := range []error{nil, missing, qrdbsdk.ErrTenantMissing, &qrdbsdk.TenantDeletedError{}} {
		if got := unlessGone(err); got != nil {
			t.Errorf("unlessGone(%v) = %v, want nil", err, got)
		}
	}
	down := errors.New("store down")
	for _, err := range []error{down, errors.Join(missing, down)} {
		if got := unlessGone(err); !errors.Is(got, down) {
			t.Errorf("unlessGone(%v) = %v, want it kept", err, got)
		}
	}
}

// A refusal is not an interruption only because the caller has also gone.
func TestInterrupted_NeedsTheCancellationAsCause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if interrupted(ctx, errors.New("refused")) {
		t.Error("a refusal under an ended context counted as an interruption")
	}
	if !interrupted(ctx, ctx.Err()) {
		t.Error("a cancelled step did not count as an interruption")
	}
	if interrupted(context.Background(), context.Canceled) {
		t.Error("a cancellation that is not the caller's counted as an interruption")
	}
}
