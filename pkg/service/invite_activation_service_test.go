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
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// inviteTestSource is an InviteActivationSource over fixed components.
type inviteTestSource struct {
	invites  iam.InviteStore
	identity *iam.IdentityStore
	manager  WebAuthnManager
}

func (s *inviteTestSource) GetInviteStore(context.Context) (iam.InviteStore, error) {
	return s.invites, nil
}

func (s *inviteTestSource) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.identity, nil
}

func (s *inviteTestSource) GetWebAuthnManager(context.Context) (WebAuthnManager, error) {
	return s.manager, nil
}

func (s *inviteTestSource) GetPIVActivator(context.Context) (*iam.PIVActivator, error) {
	return nil, nil
}

func (s *inviteTestSource) GetAuditLogger(context.Context) (iam.AuditLogger, error) {
	return nil, nil
}

// recordingWebAuthnManager records the email each ceremony was addressed by
// and fails FinishInviteRegistration with finishErr.
type recordingWebAuthnManager struct {
	stubWebAuthnManager
	beginEmail   string
	finishEmail  string
	finishErr    error
	beginTenant  string
	finishTenant string
	calls        int
}

func (m *recordingWebAuthnManager) BeginInviteRegistration(ctx context.Context, _, email string) (map[string]interface{}, error) {
	m.calls++
	m.beginEmail = email
	m.beginTenant, _ = tenantctx.Lookup(ctx)
	return map[string]interface{}{"challenge": "c"}, nil
}

func (m *recordingWebAuthnManager) FinishInviteRegistration(ctx context.Context, _, email string, _ map[string]interface{}) (*iam.AttestationResult, error) {
	m.calls++
	m.finishEmail = email
	m.finishTenant, _ = tenantctx.Lookup(ctx)
	return nil, m.finishErr
}

// fixedInviteStore returns one record from Lookup whatever it holds, and
// fails Redeem with redeemErr. It models a store that hands back a spent or
// expired record instead of refusing, and one whose redeem write fails.
type fixedInviteStore struct {
	record    iam.InviteRecord
	redeemErr error
}

func (s *fixedInviteStore) Create(context.Context, string, uint64, time.Duration) (string, *iam.InviteRecord, error) {
	return "", nil, nil
}

func (s *fixedInviteStore) Lookup(context.Context, string, string) (*iam.InviteRecord, error) {
	copied := s.record
	return &copied, nil
}

func (s *fixedInviteStore) Redeem(context.Context, string, string) (*iam.InviteRecord, error) {
	return nil, s.redeemErr
}

var errInviteTestFailure = errors.New("injected failure")

// inviteFixture is a pending user with a live invite in tenant t1.
type inviteFixture struct {
	source  *inviteTestSource
	manager *recordingWebAuthnManager
	invites *iamtest.MemoryInviteStore
	userID  uint64
	token   string
}

func newInviteFixture(t *testing.T) *inviteFixture {
	t.Helper()
	identity, userID := newCredentialTestStore(t)
	invites := iamtest.NewMemoryInviteStore()
	token, _, err := invites.Create(context.Background(), "t1", userID, time.Hour)
	if err != nil {
		t.Fatalf("Create invite: %v", err)
	}
	manager := &recordingWebAuthnManager{}
	return &inviteFixture{
		source:  &inviteTestSource{invites: invites, identity: identity, manager: manager},
		manager: manager,
		invites: invites,
		userID:  userID,
		token:   token,
	}
}

func (f *inviteFixture) service() InviteActivationService {
	return NewInviteActivationService(f.source)
}

// TestInviteActivationServiceScopeValidation fails closed on an incomplete
// scope on every verb. The errors are compared by identity because errors.Is
// compares QBError codes, and all four required-field errors share one.
func TestInviteActivationServiceScopeValidation(t *testing.T) {
	svc := newInviteFixture(t).service()
	ctx := context.Background()
	credential := map[string]interface{}{"id": "x"}

	calls := map[string]func(tenantID, token string) error{
		"GetInvite": func(tenantID, token string) error {
			_, err := svc.GetInvite(ctx, tenantID, token)
			return err
		},
		"ActivateFIDO2Begin": func(tenantID, token string) error {
			_, err := svc.ActivateFIDO2Begin(ctx, tenantID, token)
			return err
		},
		"ActivateFIDO2Finish": func(tenantID, token string) error {
			_, err := svc.ActivateFIDO2Finish(ctx, tenantID, token, credential)
			return err
		},
		"ActivatePIV": func(tenantID, token string) error {
			_, err := svc.ActivatePIV(ctx, tenantID, token, []byte("pem"))
			return err
		},
	}
	for name, call := range calls {
		if err := call("", "tok"); err != ErrInviteActivationTenantRequired {
			t.Errorf("%s missing tenant: err = %v, want ErrInviteActivationTenantRequired", name, err)
		}
		if err := call("t1", ""); err != ErrInviteActivationTokenRequired {
			t.Errorf("%s missing token: err = %v, want ErrInviteActivationTokenRequired", name, err)
		}
	}
}

// TestInviteActivationServiceInviteStoreNotWired surfaces a missing invite
// store as a wiring fault rather than as an unusable invite: a node without
// its store must not tell every invitee their link is bad.
func TestInviteActivationServiceInviteStoreNotWired(t *testing.T) {
	f := newInviteFixture(t)
	f.source.invites = nil

	_, err := f.service().GetInvite(context.Background(), "t1", f.token)
	if err != ErrInviteActivationInviteStoreNotWired {
		t.Fatalf("err = %v, want ErrInviteActivationInviteStoreNotWired", err)
	}
	if iam.IsInviteUnusable(err) {
		t.Error("a wiring fault was reported as an unusable invite")
	}
}

// TestInviteActivationServiceGetInvite returns the invited user's display
// fields, defaulting the activation method to a passkey.
func TestInviteActivationServiceGetInvite(t *testing.T) {
	f := newInviteFixture(t)

	meta, err := f.service().GetInvite(context.Background(), "t1", f.token)
	if err != nil {
		t.Fatalf("GetInvite: %v", err)
	}
	if meta.UserID != f.userID || meta.Email != "alice@example.com" {
		t.Errorf("meta = %+v, want user %d with alice@example.com", meta, f.userID)
	}
	if len(meta.AuthMethods) != 1 || meta.AuthMethods[0] != "webauthn" {
		t.Errorf("AuthMethods = %v, want [webauthn]", meta.AuthMethods)
	}
}

// TestInviteActivationServiceTenantIsolation does not resolve a token in a
// tenant other than the one that issued it.
func TestInviteActivationServiceTenantIsolation(t *testing.T) {
	f := newInviteFixture(t)

	_, err := f.service().GetInvite(context.Background(), "t2", f.token)
	if !iam.IsInviteUnusable(err) {
		t.Fatalf("err = %v, want an unusable invite", err)
	}
}

// TestInviteActivationServiceRefusesReturnedUnusableRecord treats a spent or
// expired record a store hands back exactly like one the store refused.
func TestInviteActivationServiceRefusesReturnedUnusableRecord(t *testing.T) {
	records := map[string]iam.InviteRecord{
		"spent":   {TenantID: "t1", UserID: 10001, Used: true, ExpiresAt: time.Now().Add(time.Hour)},
		"expired": {TenantID: "t1", UserID: 10001, ExpiresAt: time.Now().Add(-time.Hour)},
	}
	for name, record := range records {
		f := newInviteFixture(t)
		f.source.invites = &fixedInviteStore{record: record}

		if _, err := f.service().ActivateFIDO2Begin(context.Background(), "t1", "tok"); !iam.IsInviteUnusable(err) {
			t.Errorf("%s: err = %v, want an unusable invite", name, err)
		}
	}
}

// The activation caller is unauthenticated, so the passkey ceremony runs
// bound to the invite's own tenant, and a record of another tenant (or of
// none) is answered like an unknown token without reaching the manager
// (maintainer decision 2026-12-11).
func TestInviteActivationServiceFIDO2CeremonyBoundToInviteTenant(t *testing.T) {
	f := newInviteFixture(t)
	svc := f.service()
	if _, err := svc.ActivateFIDO2Begin(context.Background(), "t1", f.token); err != nil {
		t.Fatalf("ActivateFIDO2Begin: %v", err)
	}
	if f.manager.beginTenant != "t1" {
		t.Errorf("begin ctx tenant = %q, want t1", f.manager.beginTenant)
	}
	if _, err := svc.ActivateFIDO2Finish(context.Background(), "t1", f.token, map[string]interface{}{"id": "x"}); err != nil {
		t.Fatalf("ActivateFIDO2Finish: %v", err)
	}
	if f.manager.finishTenant != "t1" {
		t.Errorf("finish ctx tenant = %q, want t1", f.manager.finishTenant)
	}

	for _, recordTenant := range []string{"t2", ""} {
		f := newInviteFixture(t)
		f.source.invites = &fixedInviteStore{record: iam.InviteRecord{
			TenantID: recordTenant, UserID: f.userID, ExpiresAt: time.Now().Add(time.Hour),
		}}
		svc := f.service()
		if _, err := svc.ActivateFIDO2Begin(context.Background(), "t1", "tok"); !errors.Is(err, iam.ErrInviteNotFound) {
			t.Errorf("record tenant %q: begin err = %v, want ErrInviteNotFound", recordTenant, err)
		}
		if _, err := svc.ActivateFIDO2Finish(context.Background(), "t1", "tok", map[string]interface{}{"id": "x"}); !errors.Is(err, iam.ErrInviteNotFound) {
			t.Errorf("record tenant %q: finish err = %v, want ErrInviteNotFound", recordTenant, err)
		}
		if f.manager.calls != 0 {
			t.Errorf("record tenant %q: manager called %d times, want 0", recordTenant, f.manager.calls)
		}
	}
}

// TestInviteActivationServiceFIDO2Begin addresses the ceremony by the
// invited user's email, the key go-xkms stores the registration under.
func TestInviteActivationServiceFIDO2Begin(t *testing.T) {
	f := newInviteFixture(t)

	options, err := f.service().ActivateFIDO2Begin(context.Background(), "t1", f.token)
	if err != nil {
		t.Fatalf("ActivateFIDO2Begin: %v", err)
	}
	if options["challenge"] != "c" {
		t.Errorf("options = %v, want the manager's options", options)
	}
	if f.manager.beginEmail != "alice@example.com" {
		t.Errorf("ceremony email = %q, want alice@example.com", f.manager.beginEmail)
	}
}

// TestInviteActivationServiceFIDO2BeginUnconfigured reports each missing
// component by its own typed error.
func TestInviteActivationServiceFIDO2BeginUnconfigured(t *testing.T) {
	f := newInviteFixture(t)
	f.source.manager = nil
	if _, err := f.service().ActivateFIDO2Begin(context.Background(), "t1", f.token); err != ErrInviteActivationWebAuthnNotConfigured {
		t.Errorf("no manager: err = %v, want ErrInviteActivationWebAuthnNotConfigured", err)
	}

	f = newInviteFixture(t)
	f.source.identity = nil
	if _, err := f.service().ActivateFIDO2Begin(context.Background(), "t1", f.token); err != ErrInviteActivationUserNoEmail {
		t.Errorf("no identity store: err = %v, want ErrInviteActivationUserNoEmail", err)
	}
}

// TestInviteActivationServiceFIDO2Finish activates the user and spends the
// invite, so the same link cannot activate a second authenticator.
func TestInviteActivationServiceFIDO2Finish(t *testing.T) {
	f := newInviteFixture(t)
	ctx := context.Background()

	activation, err := f.service().ActivateFIDO2Finish(ctx, "t1", f.token, map[string]interface{}{"id": "x"})
	if err != nil {
		t.Fatalf("ActivateFIDO2Finish: %v", err)
	}
	if activation.UserID != f.userID || activation.Warning != "" {
		t.Errorf("activation = %+v, want user %d without a warning", activation, f.userID)
	}
	if f.manager.finishEmail != "alice@example.com" {
		t.Errorf("ceremony email = %q, want alice@example.com", f.manager.finishEmail)
	}
	user, err := f.source.identity.GetUser(ctx, "t1", f.userID)
	if err != nil || user.Lifecycle != iam.LifecycleActive {
		t.Errorf("user lifecycle = %v (err %v), want active", user, err)
	}
	if _, err := f.invites.Lookup(ctx, "t1", f.token); !iam.IsInviteUnusable(err) {
		t.Errorf("invite still usable after activation: err = %v", err)
	}
}

// TestInviteActivationServiceFIDO2FinishMissingCredential checks the invite
// before the credential, so an unusable token gets the opaque answer whatever
// the body carried, and a usable one is told what is missing.
func TestInviteActivationServiceFIDO2FinishMissingCredential(t *testing.T) {
	f := newInviteFixture(t)
	ctx := context.Background()

	if _, err := f.service().ActivateFIDO2Finish(ctx, "t1", "no-such-token", nil); !iam.IsInviteUnusable(err) {
		t.Errorf("unknown token: err = %v, want an unusable invite", err)
	}
	if _, err := f.service().ActivateFIDO2Finish(ctx, "t1", f.token, nil); err != ErrInviteActivationCredentialRequired {
		t.Errorf("usable token: err = %v, want ErrInviteActivationCredentialRequired", err)
	}
}

// TestInviteActivationServiceFIDO2FinishCeremonyFailure keeps the invite
// when the ceremony fails, so the account stays activatable.
func TestInviteActivationServiceFIDO2FinishCeremonyFailure(t *testing.T) {
	f := newInviteFixture(t)
	f.manager.finishErr = errInviteTestFailure
	ctx := context.Background()

	if _, err := f.service().ActivateFIDO2Finish(ctx, "t1", f.token, map[string]interface{}{"id": "x"}); err != errInviteTestFailure {
		t.Fatalf("err = %v, want the ceremony failure", err)
	}
	if _, err := f.invites.Lookup(ctx, "t1", f.token); err != nil {
		t.Errorf("invite consumed by a failed ceremony: err = %v", err)
	}
}

// TestInviteActivationServiceFIDO2FinishRedeemFailure reports a redeem that
// failed rather than succeeding with a one-time token left redeemable.
func TestInviteActivationServiceFIDO2FinishRedeemFailure(t *testing.T) {
	f := newInviteFixture(t)
	f.source.invites = &fixedInviteStore{
		record:    iam.InviteRecord{TenantID: "t1", UserID: f.userID, ExpiresAt: time.Now().Add(time.Hour)},
		redeemErr: errInviteTestFailure,
	}

	if _, err := f.service().ActivateFIDO2Finish(context.Background(), "t1", "tok", map[string]interface{}{"id": "x"}); !errors.Is(err, errInviteTestFailure) || !iam.IsReplayUnsafe(err) {
		t.Fatalf("err = %v, want the redeem failure", err)
	}
}

// TestInviteActivationServicePIVValidation refuses an empty certificate and
// reports a node without a PIV trust pool as not configured.
func TestInviteActivationServicePIVValidation(t *testing.T) {
	f := newInviteFixture(t)
	ctx := context.Background()

	if _, err := f.service().ActivatePIV(ctx, "t1", f.token, nil); err != ErrInviteActivationCertRequired {
		t.Errorf("empty cert: err = %v, want ErrInviteActivationCertRequired", err)
	}
	if _, err := f.service().ActivatePIV(ctx, "t1", f.token, []byte("pem")); err != ErrInviteActivationPIVNotConfigured {
		t.Errorf("no activator: err = %v, want ErrInviteActivationPIVNotConfigured", err)
	}
}

var errInviteConsumed = errors.New("invite consumed")

// consumableInviteStore holds one invite whose Lookup is refused once the
// invite is consumed, as a real store refuses a redeemed invite.
type consumableInviteStore struct {
	record   iam.InviteRecord
	token    string
	consumed bool
}

func (s *consumableInviteStore) Create(context.Context, string, uint64, time.Duration) (string, *iam.InviteRecord, error) {
	return "", nil, nil
}

func (s *consumableInviteStore) Lookup(_ context.Context, _ string, token string) (*iam.InviteRecord, error) {
	if token != s.token || s.consumed {
		return nil, errInviteConsumed
	}
	copied := s.record
	return &copied, nil
}

func (s *consumableInviteStore) Redeem(ctx context.Context, tenantID, token string) (*iam.InviteRecord, error) {
	record, err := s.Lookup(ctx, tenantID, token)
	if err != nil {
		return nil, err
	}
	s.consumed = true
	return record, nil
}

// consumingPIVActivator consumes the invite on a successful activation, or
// returns err without consuming it.
type consumingPIVActivator struct {
	store *consumableInviteStore
	err   error
}

// ActivateUser resolves the invite, then consumes it, and returns the user ID
// of the invite it resolved, as *iam.PIVActivator does.
func (a *consumingPIVActivator) ActivateUser(ctx context.Context, tenantID, token string, _ []byte) (uint64, error) {
	if a.err != nil {
		return 0, a.err
	}
	record, err := a.store.Lookup(ctx, tenantID, token)
	if err != nil {
		return 0, err
	}
	if _, err := a.store.Redeem(ctx, tenantID, token); err != nil {
		return 0, err
	}
	return record.UserID, nil
}

func newConsumablePIVService(t *testing.T) (*inviteActivationService, *consumableInviteStore) {
	t.Helper()
	store := &consumableInviteStore{record: iam.InviteRecord{UserID: 42}, token: "tok"}
	svc, ok := NewInviteActivationService(&inviteTestSource{invites: store}).(*inviteActivationService)
	if !ok {
		t.Fatal("NewInviteActivationService did not return *inviteActivationService")
	}
	return svc, store
}

func TestInviteActivationServicePIVReportsUserIDOfConsumedInvite(t *testing.T) {
	svc, store := newConsumablePIVService(t)
	ctx := context.Background()

	got, err := svc.activatePIV(ctx, &consumingPIVActivator{store: store}, "t1", "tok", []byte("pem"))
	if err != nil {
		t.Fatalf("activatePIV: %v", err)
	}
	if !store.consumed {
		t.Fatal("activator did not consume the invite")
	}
	if got == nil || got.UserID != 42 {
		t.Fatalf("activation = %+v, want UserID 42", got)
	}
}

func TestInviteActivationServicePIVActivatorFailure(t *testing.T) {
	svc, store := newConsumablePIVService(t)
	ctx := context.Background()

	got, err := svc.activatePIV(ctx, &consumingPIVActivator{store: store, err: errInviteTestFailure}, "t1", "tok", []byte("pem"))
	if !errors.Is(err, errInviteTestFailure) {
		t.Fatalf("err = %v, want errInviteTestFailure", err)
	}
	if got != nil {
		t.Fatalf("activation = %+v, want nil", got)
	}
	if store.consumed {
		t.Fatal("failed activation consumed the invite")
	}
}
