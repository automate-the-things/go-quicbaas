// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"context"
	"testing"
)

// TestAuthBridge_Linked_NoLinks refuses every sender when no link is
// configured.
func TestAuthBridge_Linked_NoLinks(t *testing.T) {
	ab, err := NewAuthBridge(AuthBridgeConfig{Mode: AuthModeLinked, TenantID: "t1"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if _, err := ab.ResolveOperator(context.Background(), "aci-x", "c", ConversationDM); !IsKind(err, ErrKindUnauthorized) {
		t.Fatalf("want unauthorized, got %v", err)
	}
}

// TestAuthBridge_GroupOnly_NoGroups refuses every group when no group is
// configured.
func TestAuthBridge_GroupOnly_NoGroups(t *testing.T) {
	ab, err := NewAuthBridge(AuthBridgeConfig{Mode: AuthModeGroupOnly, ServiceAccount: "bot", TenantID: "t"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if ab.IsGroupCommandAllowed(context.Background(), "grp-1") {
		t.Fatalf("group should not be allowed")
	}
	if _, err := ab.ResolveOperator(context.Background(), "aci", "grp-1", ConversationGroup); !IsKind(err, ErrKindUnauthorized) {
		t.Fatalf("want unauthorized, got %v", err)
	}
}

// TestAuthBridge_ResolveOperator_EmptySignalID rejects an empty sender.
func TestAuthBridge_ResolveOperator_EmptySignalID(t *testing.T) {
	ab, _ := NewAuthBridge(AuthBridgeConfig{Mode: AuthModeImplicit, ServiceAccount: "bot"})
	if _, err := ab.ResolveOperator(context.Background(), "", "c", ConversationDM); !IsKind(err, ErrKindInvalidInput) {
		t.Fatalf("want invalid_input, got %v", err)
	}
}

// TestAuthBridge_LinkedDefaultsTenant fills the configured tenant when a
// linked identity omits one.
func TestAuthBridge_LinkedDefaultsTenant(t *testing.T) {
	ab, _ := NewAuthBridge(AuthBridgeConfig{
		Mode:     AuthModeLinked,
		TenantID: "tenant-default",
		Links:    map[string]OperatorIdentity{"aci": {SubjectID: "u"}},
	})
	got, err := ab.ResolveOperator(context.Background(), "aci", "c", ConversationDM)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.TenantID != "tenant-default" {
		t.Fatalf("tenant = %q, want tenant-default", got.TenantID)
	}
	if got.SubjectID != "u" || got.SignalID != "aci" || got.Source != "link" {
		t.Fatalf("resolved identity wrong: %+v", got)
	}
}

// TestNewAuthBridge_DefaultsMode treats an empty mode as implicit.
func TestNewAuthBridge_DefaultsMode(t *testing.T) {
	if _, err := NewAuthBridge(AuthBridgeConfig{ServiceAccount: "bot"}); err != nil {
		t.Fatalf("empty mode should default to implicit: %v", err)
	}
}
