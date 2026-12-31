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

package main

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreiam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// runAuditQueryArgs parses args as the audit query command does and returns
// the filter the command sent, or nil when it sent none.
func runAuditQueryArgs(t *testing.T, args ...string) (*iam.AuditFilter, error) {
	t.Helper()
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	defer testInitLogger(t)()

	origTenant, origFormat := globalTenantID, iamOutputFormat
	globalTenantID, iamOutputFormat = "tenant_test", "table"
	defer func() { globalTenantID, iamOutputFormat = origTenant, origFormat }()

	var sent *iam.AuditFilter
	mockClient.auditClient.QueryFunc = func(_ context.Context, filter *iam.AuditFilter) (*iam.AuditQueryResponse, error) {
		sent = filter
		return &iam.AuditQueryResponse{}, nil
	}

	cmd := newIAMAuditQueryCommand()
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	return sent, err
}

// TestIAMAuditQuery_EachFlagSetsItsOwnField shows the whole request each flag
// sends, so a flag that also set another field, or none, fails.
func TestIAMAuditQuery_EachFlagSetsItsOwnField(t *testing.T) {
	outcome := func(o iam.AuditOutcome) *iam.AuditOutcome { return &o }
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		args []string
		want iam.AuditFilter
	}{
		{"no flags", []string{}, iam.AuditFilter{Limit: 100}},
		{"event-type authentication", []string{"--event-type", "authentication"},
			iam.AuditFilter{Limit: 100, EventTypes: []iam.AuditEventType{iam.AuditEventTypeAuthentication}}},
		{"event-type user_management", []string{"--event-type", "user_management"},
			iam.AuditFilter{Limit: 100, EventTypes: []iam.AuditEventType{iam.AuditEventTypeUserManagement}}},
		{"category authentication", []string{"--category", "authentication"},
			iam.AuditFilter{Limit: 100, Categories: []string{"authentication"}}},
		{"category authorization", []string{"--category", "authorization"},
			iam.AuditFilter{Limit: 100, Categories: []string{"authorization"}}},
		{"category administration", []string{"--category", "administration"},
			iam.AuditFilter{Limit: 100, Categories: []string{"administration"}}},
		{"category security", []string{"--category", "security"},
			iam.AuditFilter{Limit: 100, Categories: []string{"security"}}},
		{"outcome success", []string{"--outcome", "success"},
			iam.AuditFilter{Limit: 100, Outcome: outcome(iam.AuditOutcomeSuccess)}},
		{"outcome failure", []string{"--outcome", "failure"},
			iam.AuditFilter{Limit: 100, Outcome: outcome(iam.AuditOutcomeFailure)}},
		{"outcome denied", []string{"--outcome", "denied"},
			iam.AuditFilter{Limit: 100, Outcome: outcome(iam.AuditOutcomeDenied)}},
		{"outcome pending", []string{"--outcome", "pending"},
			iam.AuditFilter{Limit: 100, Outcome: outcome(iam.AuditOutcomePending)}},
		{"actor", []string{"--actor", "user_abc"}, iam.AuditFilter{Limit: 100, ActorID: "user_abc"}},
		{"resource", []string{"--resource", "session_001"}, iam.AuditFilter{Limit: 100, ResourceID: "session_001"}},
		{"start-time", []string{"--start-time", "2025-01-01T00:00:00Z"}, iam.AuditFilter{Limit: 100, StartTime: start}},
		{"end-time", []string{"--end-time", "2025-01-02T00:00:00Z"}, iam.AuditFilter{Limit: 100, EndTime: end}},
		{"limit", []string{"--limit", "50"}, iam.AuditFilter{Limit: 50}},
		{"offset", []string{"--offset", "10"}, iam.AuditFilter{Limit: 100, Offset: 10}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.want.TenantID = "tenant_test"
			got, err := runAuditQueryArgs(t, tt.args...)
			require.NoError(t, err)
			require.NotNil(t, got, "the command must send a query")
			assert.Equal(t, tt.want, *got)
		})
	}
}

// TestIAMAuditQuery_RefusesUnknownEventType: a name that is no event type is
// refused and names the valid ones, and no query is sent.
// TestIAMAuditQuery_AcceptsEveryRecordedEventType: each event type the audit
// service records is a valid --event-type and is sent under its own name.
func TestIAMAuditQuery_AcceptsEveryRecordedEventType(t *testing.T) {
	for _, recorded := range []coreiam.AuditEventType{
		coreiam.AuditEventAuthentication,
		coreiam.AuditEventAuthorization,
		coreiam.AuditEventUserManagement,
		coreiam.AuditEventRoleManagement,
		coreiam.AuditEventPolicyChange,
		coreiam.AuditEventMFAEvent,
		coreiam.AuditEventSessionEvent,
		coreiam.AuditEventTenantEvent,
		coreiam.AuditEventAppEvent,
		coreiam.AuditEventKeyUse,
	} {
		t.Run(string(recorded), func(t *testing.T) {
			got, err := runAuditQueryArgs(t, "--event-type", string(recorded))
			require.NoError(t, err)
			require.NotNil(t, got, "the command must send a query")
			require.Len(t, got.EventTypes, 1)
			assert.Equal(t, string(recorded), got.EventTypes[0].String())
		})
	}
}

// TestIAMAuditQuery_RefusesEmptyFilter: a filter flag given with no value,
// such as an unset shell variable, is refused like an unknown name. Sent
// without the filter, the query would print every event.
func TestIAMAuditQuery_RefusesEmptyFilter(t *testing.T) {
	for _, flag := range []string{"event-type", "category", "outcome"} {
		t.Run(flag, func(t *testing.T) {
			got, err := runAuditQueryArgs(t, "--"+flag+"=")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "--"+flag+" must be one of")
			assert.Nil(t, got, "no query may be sent")
		})
	}
}

func TestIAMAuditQuery_RefusesUnknownEventType(t *testing.T) {
	got, err := runAuditQueryArgs(t, "--event-type", "user.login")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--event-type must be one of")
	assert.Contains(t, err.Error(), "user_management")
	assert.Nil(t, got)
}

// TestIAMAuditQuery_RefusesUnknownCategory: a name that is none of the
// service's categories, such as the SDK's management, is refused with the
// list of valid names, and no query is sent.
func TestIAMAuditQuery_RefusesUnknownCategory(t *testing.T) {
	for _, name := range []string{"management", "data_access", "Security"} {
		t.Run(name, func(t *testing.T) {
			got, err := runAuditQueryArgs(t, "--category", name)
			require.Error(t, err)
			assert.Contains(t, err.Error(),
				"--category must be one of: authentication, authorization, administration, security")
			assert.Nil(t, got)
		})
	}
}

// TestIAMAuditQuery_CategoryHelpNamesTheCategories: the flag's help lists the
// four names it accepts.
func TestIAMAuditQuery_CategoryHelpNamesTheCategories(t *testing.T) {
	flag := newIAMAuditQueryCommand().Flags().Lookup("category")
	require.NotNil(t, flag, "the query command must have --category")
	assert.Contains(t, flag.Usage, "authentication, authorization, administration, security")
}
