//go:build mcp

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

package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

const (
	admissionListTool  = "quicbaas_agent_account_admission_list"
	admissionClearTool = "quicbaas_agent_account_admission_clear"
)

// admissionFixture is one orphaned admission with every field set.
func admissionFixture() service.OrphanedTurnAdmission {
	admitted := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return service.OrphanedTurnAdmission{
		TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1",
		Holder: "node-a#1f/turn-1", Node: "node-a", TurnID: "turn-1",
		AdmittedAt: admitted, ExpiresAt: admitted.Add(time.Minute),
		Unrecorded: true, HoldsEntry: true,
	}
}

// operatorBoundAdmissions answers both verbs only to an authenticated subject
// in the context, as the orchestration service does, and records what it was
// asked and by whom.
type operatorBoundAdmissions struct {
	list     *service.ListOrphanedTurnAdmissionsRequest
	clear    *service.ClearOrphanedTurnAdmissionRequest
	operator string
}

func (o *operatorBoundAdmissions) authorize(ctx context.Context) error {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated {
		return orchestration.ErrTurnAdmissionOperatorRequired
	}
	o.operator = subject.ID
	return nil
}

func (o *operatorBoundAdmissions) service() *mocks.MockAccountService {
	return &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(ctx context.Context, req *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			if err := o.authorize(ctx); err != nil {
				return nil, err
			}
			o.list = req
			page, err := orchestration.ApplyPage([]orchestration.OrphanedTurnAdmission{orchestration.OrphanedTurnAdmission(admissionFixture())},
				req.Page, orchestration.OrphanedTurnAdmissionPageSpec())
			if err != nil {
				return nil, err
			}
			return &service.ListOrphanedTurnAdmissionsResponse{
				Admissions: []service.OrphanedTurnAdmission{service.OrphanedTurnAdmission(page.Items[0])},
				Total:      page.Total, Limit: page.Limit, Timestamp: admissionFixture().ExpiresAt,
			}, nil
		},
		ClearOrphanedTurnAdmissionFunc: func(ctx context.Context, req *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			if err := o.authorize(ctx); err != nil {
				return nil, err
			}
			o.clear = req
			return &service.ClearOrphanedTurnAdmissionResponse{Admission: admissionFixture(), Timestamp: admissionFixture().ExpiresAt}, nil
		},
	}
}

// refusingAdmissions answers both verbs with refusal.
func refusingAdmissions(refusal error) *mocks.MockAccountService {
	return &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(context.Context, *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			return nil, refusal
		},
		ClearOrphanedTurnAdmissionFunc: func(context.Context, *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			return nil, refusal
		},
	}
}

// operatorCtx carries an authenticated operator of tenant-1.
func operatorCtx() context.Context {
	return auth.SubjectIntoContext(tenantctx.WithTenant(context.Background(), "tenant-1"), interfaces.Subject{
		ID: "operator-1", TenantID: "tenant-1", Authenticated: true,
	})
}

func admissionArgs() map[string]interface{} {
	return map[string]interface{}{"tenant_id": "tenant-1", "account_id": "acct-1", "session_id": "sess-1"}
}

func TestAccountTools_OrphanedAdmissionsListAndClear(t *testing.T) {
	admissions := &operatorBoundAdmissions{}
	reg := newAccountRegistry(t, admissions.service())

	result, err := reg.ExecuteTool(operatorCtx(), admissionListTool, map[string]interface{}{
		"tenant_id": "tenant-1", "account_id": "acct-1", "limit": float64(5),
	})
	require.NoError(t, err)
	decoded := decodedToolResult(t, result)
	require.Equal(t, []interface{}{map[string]interface{}{
		"tenant_id": "tenant-1", "account_id": "acct-1", "session_id": "sess-1",
		"holder": "node-a#1f/turn-1", "node": "node-a", "turn_id": "turn-1",
		"admitted_at": "2026-01-02T03:04:05Z", "expires_at": "2026-01-02T03:05:05Z",
		"unrecorded": true, "holds_entry": true,
	}}, decoded["admissions"])
	require.Equal(t, float64(1), decoded["total"])
	require.Equal(t, float64(5), decoded["limit"])
	require.NotContains(t, decoded, "next_offset")
	require.Equal(t, "tenant-1", admissions.list.TenantID)
	require.Equal(t, "acct-1", admissions.list.AccountID)

	result, err = reg.ExecuteTool(operatorCtx(), admissionClearTool, admissionArgs())
	require.NoError(t, err)
	cleared, ok := result.(*service.ClearOrphanedTurnAdmissionResponse)
	require.True(t, ok, "clear answered %T", result)
	require.Equal(t, admissionFixture(), cleared.Admission)
	require.Equal(t, service.ClearOrphanedTurnAdmissionRequest{TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1"}, *admissions.clear)
	require.Equal(t, "operator-1", admissions.operator)
}

// TestAccountTools_OrphanedAdmissionsNeedASubject also shows that an operator
// named in the arguments is not taken for the caller.
func TestAccountTools_OrphanedAdmissionsNeedASubject(t *testing.T) {
	admissions := &operatorBoundAdmissions{}
	reg := newAccountRegistry(t, admissions.service())
	args := admissionArgs()
	args["operator"] = "operator-1"

	for _, tool := range []string{admissionListTool, admissionClearTool} {
		_, err := reg.ExecuteTool(tenantctx.WithTenant(context.Background(), "tenant-1"), tool, args)
		require.ErrorIs(t, err, orchestration.ErrTurnAdmissionOperatorRequired, tool)
	}
	require.Nil(t, admissions.list)
	require.Nil(t, admissions.clear)
}

// TestAccountTools_OrphanedAdmissionRefusalsReachTheCaller checks the result
// an MCP caller reads: each refusal keeps its reason and the class gRPC gives
// it (convertAccountError), and a store failure is answered without its cause.
func TestAccountTools_OrphanedAdmissionRefusalsReachTheCaller(t *testing.T) {
	notFound := &orchestration.TurnAdmissionNotFoundError{TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1"}
	holderLive := &orchestration.TurnAdmissionHolderLiveError{TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1", Node: "node-a"}
	storeFailed := errors.New("store failed")
	for _, tc := range []struct {
		refusal error
		code    int
		message string
	}{
		{holderLive, mcptransport.MCPPreconditionFailed, holderLive.Error()},
		{notFound, mcptransport.MCPResourceNotFound, notFound.Error()},
		{orchestration.ErrTurnAdmissionOperatorRequired, mcptransport.MCPAuthenticationRequired, orchestration.ErrTurnAdmissionOperatorRequired.Error()},
		{orchestration.ErrTurnAdmissionAuditUnavailable, mcptransport.MCPServiceUnavailable, orchestration.ErrTurnAdmissionAuditUnavailable.Error()},
		{orchestration.ErrTurnAdmissionsUnsupported, mcptransport.MCPServiceUnavailable, orchestration.ErrTurnAdmissionsUnsupported.Error()},
		{&service.AccountTurnAdmissionsNotConfiguredError{}, mcptransport.MCPServiceUnavailable, "account: turn admissions not configured"},
		{storeFailed, mcptransport.JSONRPCInternalError, qberrors.ServerFailureMessage},
	} {
		reg := newAccountRegistry(t, refusingAdmissions(tc.refusal))
		for _, tool := range []string{admissionListTool, admissionClearTool} {
			_, err := reg.ExecuteTool(operatorCtx(), tool, admissionArgs())
			require.ErrorIs(t, err, tc.refusal, tool)

			result := ToolErrorResult(nil, tool, err)
			require.True(t, result.IsError, tool)
			require.Equal(t, mcptransport.ToolError{Code: tc.code}, result.StructuredContent, "%s: %v", tool, tc.refusal)
			text, ok := mcpgo.AsTextContent(result.Content[0])
			require.True(t, ok, tool)
			require.Equal(t, tc.message, text.Text, tool)
		}
	}
}

func TestAccountTools_OrphanedAdmissionListRefusesAnUnknownSort(t *testing.T) {
	reg := newAccountRegistry(t, (&operatorBoundAdmissions{}).service())
	args := admissionArgs()
	args["sort"] = "no_such_field"

	_, err := reg.ExecuteTool(operatorCtx(), admissionListTool, args)

	require.ErrorIs(t, err, orchestration.ErrPageSortFieldUnknown)
	require.ErrorContains(t, err, "no_such_field")
}

// TestAccountTools_OrphanedAdmissionUnknownSortIsInvalidInput checks the
// result an MCP caller reads for a sort field the list does not order by: an
// invalid input that names the field and the fields allowed.
func TestAccountTools_OrphanedAdmissionUnknownSortIsInvalidInput(t *testing.T) {
	reg := newAccountRegistry(t, (&operatorBoundAdmissions{}).service())
	args := admissionArgs()
	args["sort"] = "no_such_field"

	_, err := reg.ExecuteTool(operatorCtx(), admissionListTool, args)
	require.Error(t, err)

	result := ToolErrorResult(nil, admissionListTool, err)
	require.True(t, result.IsError)
	require.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPInvalidInput}, result.StructuredContent)
	text, ok := mcpgo.AsTextContent(result.Content[0])
	require.True(t, ok)
	require.Contains(t, text.Text, "no_such_field")
	require.Contains(t, text.Text, "allowed: "+strings.Join(orchestration.OrphanedTurnAdmissionPageSpec().SortFields(), ", "))
}

// TestAccountTools_OrphanedAdmissionAuditFailureHidesTheSinkError checks that a
// clear refused because its audit write failed answers with the refusal's
// stable text alone: the sink's own error, which names a file, stays on the
// server.
func TestAccountTools_OrphanedAdmissionAuditFailureHidesTheSinkError(t *testing.T) {
	const madeUpPath = "/made-up/audit/node-audit.log"
	writeFailed := fmt.Errorf("%w: %w", orchestration.ErrTurnAdmissionAuditUnavailable,
		fmt.Errorf("write %s: no space left on device", madeUpPath))
	reg := newAccountRegistry(t, refusingAdmissions(writeFailed))

	_, err := reg.ExecuteTool(operatorCtx(), admissionClearTool, admissionArgs())
	require.ErrorIs(t, err, orchestration.ErrTurnAdmissionAuditUnavailable)

	result := ToolErrorResult(nil, admissionClearTool, err)
	require.True(t, result.IsError)
	require.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPServiceUnavailable}, result.StructuredContent)
	text, ok := mcpgo.AsTextContent(result.Content[0])
	require.True(t, ok)
	require.Equal(t, orchestration.ErrTurnAdmissionAuditUnavailable.Error(), text.Text)
	require.NotContains(t, text.Text, madeUpPath)
}

func TestAccountTools_OrphanedAdmissionSchemas(t *testing.T) {
	reg := newAccountRegistry(t, &mocks.MockAccountService{})

	properties := toolSchemaProperties(t, reg, admissionListTool)
	for _, name := range []string{"tenant_id", "account_id", "limit", "offset", "sort", "q"} {
		require.Contains(t, properties, name)
	}
	for _, tool := range reg.ListTools() {
		if tool.Name == admissionClearTool {
			require.Equal(t, []string{"tenant_id", "account_id", "session_id"}, tool.InputSchema["required"])
			return
		}
	}
	t.Fatalf("tool %s is not registered", admissionClearTool)
}
