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

package iam

import (
	"context"
	"strings"
	"testing"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// Mock AppStorage for testing
type mockAppStorage struct {
	apps map[string]*Application
}

func newMockAppStorage() *mockAppStorage {
	return &mockAppStorage{
		apps: make(map[string]*Application),
	}
}

func (m *mockAppStorage) CreateApp(ctx context.Context, app *Application) error {
	if _, exists := m.apps[app.ClientID]; exists {
		return ErrTenantAlreadyExists
	}
	m.apps[app.ClientID] = app
	return nil
}

func (m *mockAppStorage) GetApp(ctx context.Context, clientID string) (*Application, error) {
	app, ok := m.apps[clientID]
	if !ok {
		return nil, ErrUserNotFound
	}
	return app, nil
}

func (m *mockAppStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	app, ok := m.apps[clientID]
	if !ok || app.TenantID != tenantID {
		return nil, ErrUserNotFound
	}
	return app, nil
}

func (m *mockAppStorage) UpdateApp(ctx context.Context, app *Application) error {
	if _, ok := m.apps[app.ClientID]; !ok {
		return ErrUserNotFound
	}
	m.apps[app.ClientID] = app
	return nil
}

// ReplaceAppIf stores a copy of next while owned accepts a copy of the stored
// record, as MemoryStorage does.
func (m *mockAppStorage) ReplaceAppIf(_ context.Context, tenantID, clientID string, owned func(*Application) bool, next *Application) (bool, error) {
	current, ok := m.apps[clientID]
	if !ok || current.TenantID != tenantID {
		return false, nil
	}
	shown := *current
	if !owned(&shown) {
		return false, nil
	}
	stored := *next
	m.apps[clientID] = &stored
	return true, nil
}

// DeleteAppIf removes the record while owned accepts a copy of it.
func (m *mockAppStorage) DeleteAppIf(_ context.Context, tenantID, clientID string, owned func(*Application) bool) (bool, error) {
	current, ok := m.apps[clientID]
	if !ok || current.TenantID != tenantID {
		return false, nil
	}
	shown := *current
	if !owned(&shown) {
		return false, nil
	}
	delete(m.apps, clientID)
	return true, nil
}

func (m *mockAppStorage) DeleteApp(ctx context.Context, clientID string) error {
	if _, ok := m.apps[clientID]; !ok {
		return ErrUserNotFound
	}
	delete(m.apps, clientID)
	return nil
}

func (m *mockAppStorage) ListApps(ctx context.Context, tenantID string, opts ListOptions) ([]*Application, error) {
	var result []*Application
	for _, app := range m.apps {
		if app.TenantID == tenantID {
			result = append(result, app)
		}
	}
	return result, nil
}

func (m *mockAppStorage) ValidateClientSecret(ctx context.Context, clientID, clientSecret string) (bool, error) {
	// This double must carry the properties under review, not just the happy
	// path. It previously returned early on an unknown client without
	// deriving, and swallowed verifyClientSecret's error -- so the OIDC tests
	// that use it ran against a fake lacking the very equalization and typed
	// refusal the real storages implement, and its comment additionally
	// claimed it accepted legacy bcrypt, which production now refuses (#118).
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if clientSecret == "" {
		return false, ErrSecretEmpty
	}

	app, ok := m.apps[clientID]
	if !ok {
		// Equalize the miss exactly as the real storages do, so an unknown
		// client costs what a known one does.
		_ = verifySecret(timingEqualizerDigest, clientSecret)
		return false, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "mock.app.validate"}
	}

	valid, err := verifyClientSecret(app.ClientSecret, clientSecret)
	if err != nil {
		return false, err
	}
	return valid, nil
}

func createTestAppManager(t *testing.T) *AppManager {
	storage := newMockAppStorage()
	return NewAppManager(storage, nil)
}

func TestAppManager_RegisterApp(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	opts := RegisterAppOptions{
		Name:           "Test App",
		RedirectURIs:   []string{"https://app.example.com/callback"},
		ResourcePrefix: "app://",
		GrantTypes:     []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken},
		ResponseTypes:  []string{ResponseTypeCode},
	}

	app, err := manager.RegisterApp(ctx, "tenant-1", opts)
	if err != nil {
		t.Fatalf("RegisterApp() error = %v", err)
	}

	if app.ClientID == "" {
		t.Error("ClientID is empty")
	}

	if app.ClientSecret == "" {
		t.Error("ClientSecret is empty")
	}

	if !strings.HasPrefix(app.ClientID, "app_tenant-1_") {
		t.Errorf("ClientID format is incorrect: %s", app.ClientID)
	}

	if !strings.HasPrefix(app.ClientSecret, "sk_") {
		t.Errorf("ClientSecret format is incorrect: %s", app.ClientSecret)
	}

	if app.Name != opts.Name {
		t.Errorf("Name = %v, want %v", app.Name, opts.Name)
	}

	if app.TenantID != "tenant-1" {
		t.Errorf("TenantID = %v, want tenant-1", app.TenantID)
	}

	if len(app.RedirectURIs) != 1 || app.RedirectURIs[0] != opts.RedirectURIs[0] {
		t.Errorf("RedirectURIs = %v, want %v", app.RedirectURIs, opts.RedirectURIs)
	}

	if len(app.GrantTypes) != 2 {
		t.Errorf("GrantTypes length = %d, want 2", len(app.GrantTypes))
	}
}

func TestAppManager_RegisterApp_Defaults(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	opts := RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: []string{"https://app.example.com/callback"},
		// GrantTypes and ResponseTypes not specified
	}

	app, err := manager.RegisterApp(ctx, "tenant-1", opts)
	if err != nil {
		t.Fatalf("RegisterApp() error = %v", err)
	}

	// Should set defaults
	if len(app.GrantTypes) == 0 {
		t.Error("GrantTypes should have defaults")
	}

	if len(app.ResponseTypes) == 0 {
		t.Error("ResponseTypes should have defaults")
	}

	// Verify default grant types
	hasAuthCode := false
	hasRefresh := false
	for _, gt := range app.GrantTypes {
		if gt == GrantTypeAuthorizationCode {
			hasAuthCode = true
		}
		if gt == GrantTypeRefreshToken {
			hasRefresh = true
		}
	}

	if !hasAuthCode {
		t.Error("default GrantTypes should include authorization_code")
	}

	if !hasRefresh {
		t.Error("default GrantTypes should include refresh_token")
	}
}

func TestAppManager_RegisterApp_ValidationErrors(t *testing.T) {
	manager := createTestAppManager(t)
	ctx := context.Background()

	tests := []struct {
		name    string
		opts    RegisterAppOptions
		wantErr bool
	}{
		{
			name: "missing name",
			opts: RegisterAppOptions{
				RedirectURIs: []string{"https://app.example.com/callback"},
			},
			wantErr: true,
		},
		{
			name: "missing redirect URIs",
			opts: RegisterAppOptions{
				Name: "Test App",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := manager.RegisterApp(ctx, "tenant-1", tt.opts)
			if (err != nil) != tt.wantErr {
				t.Errorf("RegisterApp() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestAppManager_GetApp(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register an app first
	opts := RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: []string{"https://app.example.com/callback"},
	}

	registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
	if err != nil {
		t.Fatalf("RegisterApp() error = %v", err)
	}

	// Get the app
	app, err := manager.GetApp(ctx, registered.ClientID)
	if err != nil {
		t.Fatalf("GetApp() error = %v", err)
	}

	if app.ClientID != registered.ClientID {
		t.Errorf("ClientID = %v, want %v", app.ClientID, registered.ClientID)
	}

	// Client secret should not be returned
	if app.ClientSecret != "" {
		t.Error("GetApp() should not return client secret")
	}
}

func TestAppManager_UpdateApp(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register an app first
	opts := RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: []string{"https://app.example.com/callback"},
	}

	registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
	if err != nil {
		t.Fatalf("RegisterApp() error = %v", err)
	}

	// Update the app
	newName := "Updated App"
	newRedirectURIs := []string{"https://app.example.com/callback", "https://app2.example.com/callback"}
	updateOpts := UpdateAppOptions{
		Name:         &newName,
		RedirectURIs: &newRedirectURIs,
	}

	updated, err := manager.UpdateApp(ctx, registered.ClientID, updateOpts)
	if err != nil {
		t.Fatalf("UpdateApp() error = %v", err)
	}

	if updated.Name != newName {
		t.Errorf("Name = %v, want %v", updated.Name, newName)
	}

	if len(updated.RedirectURIs) != 2 {
		t.Errorf("RedirectURIs length = %d, want 2", len(updated.RedirectURIs))
	}

	// Updated timestamp should be set
	if updated.Updated.Before(registered.Created) {
		t.Error("Updated timestamp should be after Created")
	}
}

func TestAppManager_DeleteApp(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register an app first
	opts := RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: []string{"https://app.example.com/callback"},
	}

	registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
	if err != nil {
		t.Fatalf("RegisterApp() error = %v", err)
	}

	// Delete the app
	if err := manager.DeleteApp(ctx, registered.ClientID); err != nil {
		t.Fatalf("DeleteApp() error = %v", err)
	}

	// Verify it's deleted
	_, err = manager.GetApp(ctx, registered.ClientID)
	if err == nil {
		t.Error("GetApp() should return error for deleted app")
	}
}

func TestAppManager_ListApps(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register multiple apps
	for i := 0; i < 3; i++ {
		opts := RegisterAppOptions{
			Name:         "Test App",
			RedirectURIs: []string{"https://app.example.com/callback"},
		}
		if _, err := manager.RegisterApp(ctx, "tenant-1", opts); err != nil {
			t.Fatalf("RegisterApp() error = %v", err)
		}
	}

	// List apps
	apps, err := manager.ListApps(ctx, "tenant-1", ListOptions{})
	if err != nil {
		t.Fatalf("ListApps() error = %v", err)
	}

	if len(apps) != 3 {
		t.Errorf("ListApps() returned %d apps, want 3", len(apps))
	}

	// Verify secrets are not returned
	for _, app := range apps {
		if app.ClientSecret != "" {
			t.Error("ListApps() should not return client secrets")
		}
	}
}

func TestAppManager_RotateSecret(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register an app first
	opts := RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: []string{"https://app.example.com/callback"},
	}

	registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
	if err != nil {
		t.Fatalf("RegisterApp() error = %v", err)
	}

	originalSecret := registered.ClientSecret

	// Wait a moment to ensure timestamp difference
	time.Sleep(10 * time.Millisecond)

	// Rotate the secret
	rotated, err := manager.RotateSecret(ctx, registered.ClientID)
	if err != nil {
		t.Fatalf("RotateSecret() error = %v", err)
	}

	if rotated.ClientSecret == "" {
		t.Error("RotateSecret() returned empty secret")
	}

	if rotated.ClientSecret == originalSecret {
		t.Error("RotateSecret() should return a new secret")
	}

	// Updated timestamp should be set
	if !rotated.Updated.After(registered.Created) {
		t.Error("Updated timestamp should be after Created")
	}
}

func TestAppManager_ValidateClient(t *testing.T) {
	t.Parallel()

	manager := createTestAppManager(t)
	ctx := context.Background()

	// Register an app
	opts := RegisterAppOptions{
		Name:         "Test App",
		RedirectURIs: []string{"https://app.example.com/callback"},
	}

	registered, err := manager.RegisterApp(ctx, "tenant-1", opts)
	if err != nil {
		t.Fatalf("RegisterApp() error = %v", err)
	}

	// Test valid credentials
	app, err := manager.ValidateClient(ctx, registered.ClientID, registered.ClientSecret)
	if err != nil {
		t.Errorf("ValidateClient() error = %v", err)
	}

	if app == nil {
		t.Fatal("ValidateClient() returned nil app")
	}

	if app.ClientID != registered.ClientID {
		t.Errorf("ClientID = %v, want %v", app.ClientID, registered.ClientID)
	}

	// Test invalid secret
	_, err = manager.ValidateClient(ctx, registered.ClientID, "wrong-secret")
	if err == nil {
		t.Error("ValidateClient() should fail with invalid secret")
	}

	// Test invalid client ID
	_, err = manager.ValidateClient(ctx, "nonexistent", registered.ClientSecret)
	if err == nil {
		t.Error("ValidateClient() should fail with invalid client ID")
	}
}

func TestGenerateClientID(t *testing.T) {
	id1, err := generateClientID("tenant-1")
	if err != nil {
		t.Fatalf("generateClientID() error = %v", err)
	}

	id2, err := generateClientID("tenant-1")
	if err != nil {
		t.Fatalf("generateClientID() error = %v", err)
	}

	if id1 == id2 {
		t.Error("generateClientID() should return unique IDs")
	}

	if !strings.HasPrefix(id1, "app_tenant-1_") {
		t.Errorf("client ID format is incorrect: %s", id1)
	}
}

func TestGenerateClientSecret(t *testing.T) {
	t.Parallel()

	plaintext1, hashed1, err := generateClientSecret()
	if err != nil {
		t.Fatalf("generateClientSecret() error = %v", err)
	}

	plaintext2, hashed2, err := generateClientSecret()
	if err != nil {
		t.Fatalf("generateClientSecret() error = %v", err)
	}

	// Plaintexts should be different
	if plaintext1 == plaintext2 {
		t.Error("generateClientSecret() should return unique secrets")
	}

	// Hashes should be different
	if hashed1 == hashed2 {
		t.Error("generateClientSecret() should return unique hashes")
	}

	// Plaintext should start with sk_
	if !strings.HasPrefix(plaintext1, "sk_") {
		t.Errorf("plaintext format is incorrect: %s", plaintext1)
	}

	// New secrets must be stored as PBKDF2 digests, never bcrypt (#37).
	if !strings.HasPrefix(hashed1, "$pbkdf2-sha256$") {
		t.Errorf("hash is not a PBKDF2 digest: %s", hashed1)
	}

	// Should be able to verify plaintext against hash
	if ok, _ := verifyClientSecret(hashed1, plaintext1); !ok {
		t.Error("verifyClientSecret() failed for valid secret")
	}

	if ok, _ := verifyClientSecret(hashed1, plaintext2); ok {
		t.Error("verifyClientSecret() should fail for wrong secret")
	}
}

func TestValidateClientSecret(t *testing.T) {
	t.Parallel()

	plaintext, hashed, err := generateClientSecret()
	if err != nil {
		t.Fatalf("generateClientSecret() error = %v", err)
	}

	tests := []struct {
		name      string
		plaintext string
		hashed    string
		want      bool
	}{
		{
			name:      "valid secret",
			plaintext: plaintext,
			hashed:    hashed,
			want:      true,
		},
		{
			name:      "invalid secret",
			plaintext: "wrong-secret",
			hashed:    hashed,
			want:      false,
		},
		{
			name:      "empty secret",
			plaintext: "",
			hashed:    hashed,
			want:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, _ := verifyClientSecret(tt.hashed, tt.plaintext); got != tt.want {
				t.Errorf("verifyClientSecret() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestConstantTimeCompare(t *testing.T) {
	tests := []struct {
		name string
		a    string
		b    string
		want bool
	}{
		{
			name: "equal strings",
			a:    "hello world",
			b:    "hello world",
			want: true,
		},
		{
			name: "different strings same length",
			a:    "hello world",
			b:    "hello there",
			want: false,
		},
		{
			name: "different strings different length",
			a:    "hello",
			b:    "hello world",
			want: false,
		},
		{
			name: "empty strings",
			a:    "",
			b:    "",
			want: true,
		},
		{
			name: "one empty one non-empty",
			a:    "hello",
			b:    "",
			want: false,
		},
		{
			name: "special characters equal",
			a:    "test@#$%^&*()_+{}",
			b:    "test@#$%^&*()_+{}",
			want: true,
		},
		{
			name: "special characters different",
			a:    "test@#$%^&*()_+{}",
			b:    "test@#$%^&*()_+{]",
			want: false,
		},
		{
			name: "unicode equal",
			a:    "hello世界",
			b:    "hello世界",
			want: true,
		},
		{
			name: "unicode different",
			a:    "hello世界",
			b:    "hello世间",
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := constantTimeCompare(tt.a, tt.b)
			if got != tt.want {
				t.Errorf("constantTimeCompare(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

// RegisterAgentAppRecorded hands its observer the record it asks the store to
// write, with the secret already hashed, both when it creates the application
// and when it rotates the secret of an existing one.
func TestRegisterAgentAppRecorded_PassesTheStoredRecord(t *testing.T) {
	t.Parallel()

	const tenantID = "automatethethings"
	storage := NewMemoryStorage()
	mgr := NewAppManager(storage, nil)
	var recorded []*Application
	record := func(stored *Application) { recorded = append(recorded, stored) }

	for i, step := range []string{"create", "rotate"} {
		app, err := mgr.RegisterAgentAppRecorded(context.Background(), tenantID, "agent-gpu-01",
			agentAppOptions(tenantID, "agent-gpu-01"), record)
		if err != nil {
			t.Fatalf("%s: RegisterAgentAppRecorded: %v", step, err)
		}
		if len(recorded) != i+1 {
			t.Fatalf("%s: observer called %d times in all, want %d", step, len(recorded), i+1)
		}
		got := recorded[i]
		if got.ClientSecret == "" || got.ClientSecret == app.ClientSecret {
			t.Fatalf("%s: the observer got secret %q, want the hash, not the returned plaintext", step, got.ClientSecret)
		}
		stored, err := storage.GetApp(context.Background(), app.ClientID)
		if err != nil {
			t.Fatalf("%s: GetApp: %v", step, err)
		}
		if stored.ClientSecret != got.ClientSecret {
			t.Fatalf("%s: the observer got secret %q, the store holds %q", step, got.ClientSecret, stored.ClientSecret)
		}
		if got.ClientID != app.ClientID || got.TenantID != tenantID {
			t.Fatalf("%s: the observer got client %q in tenant %q", step, got.ClientID, got.TenantID)
		}
	}
}
