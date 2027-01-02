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
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// TestIAMMappersAppRegisterGrantTypes exercises mapAppRegisterRequest and
// convertGrantTypes by sending integer grant-type enums in the app body.
func TestIAMMappersAppRegisterGrantTypes(t *testing.T) {
	var body map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"client_id":"c1"}`))
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	_, err := tr.Request(context.Background(), iamAppServicePrefix, "Register",
		map[string]interface{}{"tenant_id": "t1", "app": map[string]interface{}{
			"name":            "myapp",
			"grant_types":     []interface{}{float64(0), float64(1), float64(2), "custom"},
			"resource_prefix": "/api",
		}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	gts, ok := body["grant_types"].([]interface{})
	if !ok || len(gts) != 4 {
		t.Fatalf("expected 4 converted grant types, got %v", body["grant_types"])
	}
	if gts[0] != "authorization_code" || gts[1] != "client_credentials" || gts[3] != "custom" {
		t.Errorf("unexpected grant type conversion: %v", gts)
	}
}

// TestIAMMappersImpersonationDuration exercises mapImpersonationRequest,
// convertDuration and formatDuration with a nanosecond duration value.
func TestIAMMappersImpersonationDuration(t *testing.T) {
	var body map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session_id":"s1"}`))
	}))
	defer server.Close()

	tr := newTestTransport(t, server)

	cases := []struct {
		name    string
		nanos   float64
		wantDur string
	}{
		{"hours and minutes", float64(90 * time.Minute), "1h30m"},
		{"whole hours", float64(2 * time.Hour), "2h"},
		{"minutes only", float64(45 * time.Minute), "45m"},
		{"seconds only", float64(30 * time.Second), "30s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body = nil
			_, err := tr.Request(context.Background(), iamAdminServicePrefix, "StartImpersonation",
				map[string]interface{}{"impersonation": map[string]interface{}{
					"target_user_id": "u2", "duration": tc.nanos}})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if body["duration"] != tc.wantDur {
				t.Errorf("duration: want %q, got %v", tc.wantDur, body["duration"])
			}
		})
	}
}

// TestIAMMappersTenantSettings exercises mapTenantCreateRequest,
// mapTenantSettings and convertSettingValue.
func TestIAMMappersTenantSettings(t *testing.T) {
	var body map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"t1"}`))
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	_, err := tr.Request(context.Background(), iamTenantServicePrefix, "Create",
		map[string]interface{}{"request": map[string]interface{}{
			"display_name": "Acme",
			"settings": map[string]interface{}{
				"max_users":    "50",
				"mfa_required": "true",
				"theme":        "dark",
			},
		}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if body["name"] != "Acme" {
		t.Errorf("expected display_name fallback to name, got %v", body["name"])
	}
	if _, present := body["quotas"]; present {
		t.Errorf("quotas must not be synthesized from settings, got %v", body["quotas"])
	}
	settings, ok := body["settings"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected settings retained, got %v", body["settings"])
	}
	if settings["mfa_required"] != true {
		t.Errorf("expected mfa_required converted to bool, got %v", settings["mfa_required"])
	}
	if settings["max_users"] != float64(50) {
		t.Errorf("expected max_users=50 kept in settings as int, got %v", settings["max_users"])
	}
}

// TestIAMMappersAdminCreateAssignment exercises mapAdminCreateAssignmentRequest
// with the full field set including a zero-time expiry that must be skipped.
func TestIAMMappersAdminCreateAssignment(t *testing.T) {
	var body map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"assignment_id":"a1"}`))
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	_, err := tr.Request(context.Background(), iamAdminServicePrefix, "CreateAssignment",
		map[string]interface{}{
			"user_id":     "u1",
			"role_id":     "tenant_admin",
			"tenant_ids":  []interface{}{"t1", "t2"},
			"permissions": []interface{}{"read", "write"},
			"granted_by":  "admin",
			"expires_at":  "0001-01-01T00:00:00Z",
			"metadata":    map[string]interface{}{"note": "x"},
		})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if body["admin_role"] != "tenant_admin" {
		t.Errorf("expected role_id mapped to admin_role, got %v", body["admin_role"])
	}
	if _, present := body["expires_at"]; present {
		t.Error("zero-time expires_at should have been skipped")
	}
	if body["granted_by"] != "admin" {
		t.Errorf("expected granted_by copied, got %v", body["granted_by"])
	}
}

func TestIAMMappersAdminAssignmentTenantIDsFromSDKRequest(t *testing.T) {
	var body map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"assignment_id":"a1"}`))
	}))
	defer server.Close()

	tr := newTestTransport(t, server)

	assertTenantIDs := func(t *testing.T, want string) {
		t.Helper()
		got, ok := body["tenant_ids"].([]interface{})
		if !ok || len(got) != 1 || got[0] != want {
			t.Fatalf("expected body tenant_ids [%s], got %v", want, body["tenant_ids"])
		}
	}

	_, err := tr.Request(context.Background(), iamAdminServicePrefix, "CreateAssignment",
		&iam.CreateAdminAssignmentRequest{
			AdminID:   "u1",
			RoleID:    "tenant_admin",
			GrantedBy: "admin",
			TenantID:  "ctx",
			TenantIDs: []string{"t1"},
		})
	if err != nil {
		t.Fatalf("create: unexpected error: %v", err)
	}
	assertTenantIDs(t, "t1")

	// The SDK admin client sends a struct envelope; mirror its JSON shape.
	_, err = tr.Request(context.Background(), iamAdminServicePrefix, "UpdateAssignment",
		&struct {
			AssignmentID string                            `json:"assignment_id"`
			Update       *iam.UpdateAdminAssignmentRequest `json:"update"`
		}{
			AssignmentID: "a1",
			Update:       &iam.UpdateAdminAssignmentRequest{TenantIDs: []string{"t2"}},
		})
	if err != nil {
		t.Fatalf("update: unexpected error: %v", err)
	}
	assertTenantIDs(t, "t2")
}

// newAssignmentRecorder returns an SDK admin client over a REST server that
// records the assignment bodies it receives.
func newAssignmentRecorder(t *testing.T) (iam.AdminClient, *[]map[string]interface{}) {
	t.Helper()
	bodies := &[]map[string]interface{}{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		*bodies = append(*bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"a1"}`))
	}))
	t.Cleanup(server.Close)
	return iam.NewAdminClient(newTestTransport(t, server)), bodies
}

func recordAssignmentUpdate(t *testing.T, update *iam.UpdateAdminAssignmentRequest) map[string]interface{} {
	t.Helper()
	admin, bodies := newAssignmentRecorder(t)
	if _, err := admin.UpdateAssignment(context.Background(), "a1", update); err != nil {
		t.Fatalf("UpdateAssignment: %v", err)
	}
	if len(*bodies) != 1 {
		t.Fatalf("server received %d request(s), want 1", len(*bodies))
	}
	return (*bodies)[0]
}

func assertAssignmentLimits(t *testing.T, body map[string]interface{}) {
	t.Helper()
	if want := []interface{}{"user:delete"}; !reflect.DeepEqual(body["denied_permissions"], want) {
		t.Errorf("denied_permissions = %v, want %v", body["denied_permissions"], want)
	}
	want := []interface{}{map[string]interface{}{"resource_type": "user", "resource_pattern": "user:eng-*"}}
	if !reflect.DeepEqual(body["resource_scopes"], want) {
		t.Errorf("resource_scopes = %v, want %v", body["resource_scopes"], want)
	}
	if v, ok := body["constraints"]; ok {
		t.Errorf("constraints = %v, want absent: the server has no such field", v)
	}
}

func assignmentConstraints() *iam.AdminConstraints {
	return &iam.AdminConstraints{
		DeniedOperations: []string{"user:delete"},
		ResourceFilters:  []iam.ResourceFilter{{Type: "user", Pattern: "user:eng-*"}},
	}
}

func TestUpdateAdminAssignment_KeepsActiveAndExpiry(t *testing.T) {
	body := recordAssignmentUpdate(t, &iam.UpdateAdminAssignmentRequest{Permissions: []string{"user:read"}})
	if want := map[string]interface{}{"permissions": []interface{}{"user:read"}}; !reflect.DeepEqual(body, want) {
		t.Errorf("body = %v, want %v", body, want)
	}
}

func TestUpdateAdminAssignment_SendsWhatTheCallerSet(t *testing.T) {
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	status := iam.AdminAssignmentStatusSuspended
	body := recordAssignmentUpdate(t, &iam.UpdateAdminAssignmentRequest{
		Status: &status, ExpiresAt: expiry, Constraints: assignmentConstraints(),
	})
	if body["active"] != false {
		t.Errorf("active = %v, want false", body["active"])
	}
	if body["expires_at"] != "2030-01-02T03:04:05Z" {
		t.Errorf("expires_at = %v", body["expires_at"])
	}
	assertAssignmentLimits(t, body)
}

func TestUpdateAdminAssignment_NarrowsTenants(t *testing.T) {
	body := recordAssignmentUpdate(t, &iam.UpdateAdminAssignmentRequest{TenantIDs: []string{"t1"}})
	if want := map[string]interface{}{"tenant_ids": []interface{}{"t1"}}; !reflect.DeepEqual(body, want) {
		t.Errorf("body = %v, want %v", body, want)
	}
}

func TestCreateAdminAssignment_KeepsLimits(t *testing.T) {
	admin, bodies := newAssignmentRecorder(t)
	if _, err := admin.CreateAssignment(context.Background(), &iam.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", GrantedBy: "a",
		ExpiresAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC), Constraints: assignmentConstraints(),
	}); err != nil {
		t.Fatalf("CreateAssignment: %v", err)
	}
	if len(*bodies) != 1 {
		t.Fatalf("server received %d request(s), want 1", len(*bodies))
	}
	if got := (*bodies)[0]["expires_at"]; got != "2030-01-02T03:04:05Z" {
		t.Errorf("expires_at = %v", got)
	}
	assertAssignmentLimits(t, (*bodies)[0])
}

// TestAdminAssignment_RefusesUnstoredLimits: a limit no server stores is
// refused by the SDK client, and an unstored constraint handed to the
// transport directly is refused there. Neither reaches the server.
func TestAdminAssignment_RefusesUnstoredLimits(t *testing.T) {
	yes := true
	admin, bodies := newAssignmentRecorder(t)
	h := &iamRESTHandler{}
	unstored := map[string]interface{}{"ip_allowlist": []interface{}{"192.0.2.0/24"}}
	ctx := context.Background()

	_, createErr := admin.CreateAssignment(ctx, &iam.CreateAdminAssignmentRequest{
		AdminID: "1", RoleID: "tenant_admin", RequiresMFA: true, RequiresApproval: true,
	})
	_, updateErr := admin.UpdateAssignment(ctx, "a1", &iam.UpdateAdminAssignmentRequest{RequiresMFA: &yes})
	_, rawCreateErr := h.handleAdminRequest(ctx, "CreateAssignment", map[string]interface{}{"constraints": unstored})
	_, rawUpdateErr := h.handleAdminRequest(ctx, "UpdateAssignment", map[string]interface{}{
		"assignment_id": "a1", "update": map[string]interface{}{"constraints": unstored},
	})
	for call, err := range map[string]error{
		"create": createErr, "update": updateErr, "raw create": rawCreateErr, "raw update": rawUpdateErr,
	} {
		if !errors.Is(err, iam.ErrAdminAssignmentFieldNotStored) {
			t.Errorf("%s: err = %v, want ErrAdminAssignmentFieldNotStored", call, err)
		}
	}
	if len(*bodies) != 0 {
		t.Errorf("server received %d request(s), want none", len(*bodies))
	}
}

// TestIAMMappersPolicyServerFormat exercises mapServerPolicyToSDK,
// transformServerRulesToSDK and mapServerPolicyListToSDK by returning a
// server-format policy from Create and List.
func TestIAMMappersPolicyServerFormat(t *testing.T) {
	serverPolicy := `{
		"apiVersion": "iam/v1",
		"kind": "Policy",
		"metadata": {"name":"p1","tenant":"t1","description":"d","priority":5,"created":"2025-01-01T00:00:00Z","updated":"2025-01-02T00:00:00Z"},
		"spec": {
			"effect": "allow",
			"enabled": true,
			"targets": ["svc"],
			"conditions": {"k":"v"},
			"rules": [{
				"actions": ["read","write"],
				"resources": ["doc/*"],
				"subjects": {"authenticated": true, "users": ["u1","u2"]}
			}]
		}
	}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(serverPolicy))
		} else {
			_, _ = w.Write([]byte(`{"policies":[` + serverPolicy + `],"total":1}`))
		}
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	ctx := context.Background()

	t.Run("Create transforms server policy", func(t *testing.T) {
		resp, err := tr.Request(ctx, iamPolicyServicePrefix, "Create",
			map[string]interface{}{"tenant_id": "t1", "request": map[string]interface{}{"name": "p1"}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		m, ok := resp.(map[string]interface{})
		if !ok {
			t.Fatalf("expected mapped policy, got %T", resp)
		}
		if m["name"] != "p1" || m["tenant_id"] != "t1" || m["effect"] != 1 { // the SDK's EffectAllow
			t.Errorf("unexpected mapped policy: %v", m)
		}
		rules, ok := m["rules"].([]interface{})
		if !ok || len(rules) != 1 {
			t.Fatalf("expected 1 transformed rule, got %v", m["rules"])
		}
		rule := rules[0].(map[string]interface{})
		actions := rule["actions"].([]interface{})
		if actions[0].(map[string]interface{})["pattern"] != "read" {
			t.Errorf("expected action pattern matcher, got %v", actions)
		}
		subjects := rule["subjects"].([]interface{})
		if len(subjects) != 3 {
			t.Errorf("expected 3 subject matchers (authenticated + 2 users), got %v", subjects)
		}
	})

	t.Run("List transforms server policies", func(t *testing.T) {
		resp, err := tr.Request(ctx, iamPolicyServicePrefix, "List",
			map[string]interface{}{"tenant_id": "t1"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		m, ok := resp.(map[string]interface{})
		if !ok {
			t.Fatalf("expected mapped list, got %T", resp)
		}
		if m["total_count"] != float64(1) {
			t.Errorf("expected total_count=1, got %v", m["total_count"])
		}
		policies, ok := m["policies"].([]interface{})
		if !ok || len(policies) != 1 {
			t.Fatalf("expected 1 mapped policy, got %v", m["policies"])
		}
	})
}
