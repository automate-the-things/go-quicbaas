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

package grpc

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// PEP Service handlers

// handlePEPCheck handles PEP Check requests.
func (h *iamHandler) handlePEPCheck(ctx context.Context, client iampb.PEPServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handlePEPCheck", "invalid request type")
	}

	// Extract from nested "request" field if present (SDK wraps in checkRequestInternal).
	if nested, ok := reqMap["request"].(map[string]interface{}); ok {
		reqMap = nested
	}

	subjectMap, _ := getMap(reqMap, "subject")
	action, _ := getString(reqMap, "action")
	resource, _ := getString(reqMap, "resource")
	contextMap, _ := getStringMap(reqMap, "context")
	tenantID, _ := getString(reqMap, "tenant_id")

	var subject *iampb.Subject
	if subjectMap != nil {
		subject = extractSubjectFromMap(subjectMap)
	}

	pbReq := &iampb.CheckRequest{
		Subject:  subject,
		Action:   action,
		Resource: resource,
		Context:  contextMap,
		TenantId: tenantID,
	}

	resp, err := client.Check(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handlePEPCheck")
	}

	return &iam.CheckResponse{
		Allowed:          resp.Allowed,
		MatchedPolicy:    resp.MatchedPolicy,
		MatchedRule:      resp.MatchedRule,
		EvaluationTimeNs: resp.EvaluationTimeNs,
		Timestamp:        time.Now(),
	}, nil
}

// handlePEPCheckBatch handles PEP CheckBatch requests.
func (h *iamHandler) handlePEPCheckBatch(ctx context.Context, client iampb.PEPServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handlePEPCheckBatch", "invalid request type")
	}

	// Extract from nested "request" field if present (SDK wraps in checkBatchRequestInternal).
	if nested, ok := reqMap["request"].(map[string]interface{}); ok {
		reqMap = nested
	}

	// Parse every item before the first RPC, so a malformed item sends nothing.
	groups, err := parsePEPBatchGroups(reqMap)
	if err != nil {
		return nil, err
	}
	stopOnDeny, _ := getBool(reqMap, "stop_on_deny")

	out := &iam.CheckBatchResponse{Results: []iam.CheckResponse{}, AllAllowed: true}
	for _, group := range groups {
		resp, err := sendPEPBatchGroup(ctx, client, group, stopOnDeny)
		if err != nil {
			return nil, err
		}
		denied := appendPEPBatchResults(out, resp)
		if denied && stopOnDeny {
			break
		}
	}
	return out, nil
}

// pepBatchGroup is one run of consecutive batch items that share a subject,
// an action and a context. The wire CheckBatch request carries one subject,
// action and context, so each group is one RPC.
type pepBatchGroup struct {
	subject   *iampb.Subject
	action    string
	context   map[string]string
	resources []string
}

// sameDecisionInput reports whether an item with this subject, action and
// context is decided exactly like the items of the group.
func (g *pepBatchGroup) sameDecisionInput(subject *iampb.Subject, action string, contextMap map[string]string) bool {
	return proto.Equal(
		&iampb.CheckBatchRequest{Subject: g.subject, Action: g.action, Context: g.context},
		&iampb.CheckBatchRequest{Subject: subject, Action: action, Context: contextMap},
	)
}

// parsePEPBatchGroups turns a CheckBatch request into the groups to send, in
// request order. The SDK shape lists one item per request; the proto shape
// (subject, action, resources and context at the top level) is one group.
func parsePEPBatchGroups(reqMap map[string]interface{}) ([]pepBatchGroup, error) {
	requestsVal, ok := reqMap["requests"]
	if !ok {
		group := pepBatchGroup{}
		if subjectMap, _ := getMap(reqMap, "subject"); subjectMap != nil {
			group.subject = extractSubjectFromMap(subjectMap)
		}
		group.action, _ = getString(reqMap, "action")
		group.resources, _ = getStringSlice(reqMap, "resources")
		group.context, _ = getStringMap(reqMap, "context")
		return []pepBatchGroup{group}, nil
	}

	var items []interface{}
	switch r := requestsVal.(type) {
	case []interface{}:
		items = r
	case []map[string]interface{}:
		for _, m := range r {
			items = append(items, m)
		}
	default:
		return nil, errors.NewInvalidInput("handlePEPCheckBatch", "requests must be a list of check requests")
	}
	if len(items) == 0 {
		return nil, errors.NewInvalidInput("handlePEPCheckBatch", "at least one request is required")
	}

	var groups []pepBatchGroup
	for i, raw := range items {
		item, err := parsePEPBatchItem(i, raw)
		if err != nil {
			return nil, err
		}
		// Join consecutive items only, so the answers stay in request order.
		if n := len(groups); n > 0 && groups[n-1].sameDecisionInput(item.subject, item.action, item.context) {
			groups[n-1].resources = append(groups[n-1].resources, item.resources...)
			continue
		}
		groups = append(groups, item)
	}
	return groups, nil
}

// parsePEPBatchItem turns one item of the requests list into a group of one
// resource with the item's own subject, action, context and tenant.
func parsePEPBatchItem(index int, raw interface{}) (pepBatchGroup, error) {
	invalid := func(message string) (pepBatchGroup, error) {
		return pepBatchGroup{}, errors.NewInvalidInput("handlePEPCheckBatch", message).
			WithContext("request_index", index)
	}

	item, ok := raw.(map[string]interface{})
	if !ok {
		return invalid("request is not an object")
	}
	subjectMap, _ := getMap(item, "subject")
	if subjectMap == nil {
		return invalid("subject is required")
	}
	subject := extractSubjectFromMap(subjectMap)
	if subject.GetId() == "" {
		return invalid("subject ID is required")
	}
	action, _ := getString(item, "action")
	if action == "" {
		return invalid("action is required")
	}
	resource, _ := getString(item, "resource")
	if resource == "" {
		return invalid("resource is required")
	}
	contextMap, _ := getStringMap(item, "context")

	// The item's own tenant, when set, is the tenant the subject is decided in.
	if tenantID, _ := getString(item, "tenant_id"); tenantID != "" {
		subject.TenantId = tenantID
	}

	return pepBatchGroup{
		subject:   subject,
		action:    action,
		context:   contextMap,
		resources: []string{resource},
	}, nil
}

// sendPEPBatchGroup sends one group and checks that the answer has one
// result for each resource, or, with stop_on_deny, ends with a denial.
func sendPEPBatchGroup(ctx context.Context, client iampb.PEPServiceClient, group pepBatchGroup, stopOnDeny bool) (*iampb.CheckBatchResponse, error) {
	resp, err := client.CheckBatch(ctx, &iampb.CheckBatchRequest{
		Subject:    group.subject,
		Action:     group.action,
		Resources:  group.resources,
		Context:    group.context,
		StopOnDeny: stopOnDeny,
	})
	if err != nil {
		return nil, convertGRPCError(err, "handlePEPCheckBatch")
	}

	got, want := len(resp.GetResults()), len(group.resources)
	if got == want {
		return resp, nil
	}
	if stopOnDeny && got > 0 && got < want && !resp.GetResults()[got-1] {
		return resp, nil
	}
	return nil, errors.NewInternal("handlePEPCheckBatch",
		fmt.Sprintf("server returned %d results for %d resources", got, want))
}

// appendPEPBatchResults adds the results of one group to the batch answer and
// reports whether the group holds a denial.
func appendPEPBatchResults(out *iam.CheckBatchResponse, resp *iampb.CheckBatchResponse) bool {
	denied := false
	for _, allowed := range resp.GetResults() {
		cr := iam.CheckResponse{Allowed: allowed, Effect: iam.EffectDeny}
		if allowed {
			cr.Effect = iam.EffectAllow
			out.AllowedCount++
		} else {
			denied = true
			out.AllAllowed = false
			out.DeniedCount++
		}
		out.Results = append(out.Results, cr)
	}
	out.TotalEvaluationTimeNs += resp.GetEvaluationTimeNs()
	return denied
}

// extractSubjectFromMap extracts a Subject proto from a map representation.
func extractSubjectFromMap(subjectMap map[string]interface{}) *iampb.Subject {
	subjectID, _ := getString(subjectMap, "id")
	subjectTenantID, _ := getString(subjectMap, "tenant_id")
	roles, _ := getStringSlice(subjectMap, "roles")
	groups, _ := getStringSlice(subjectMap, "groups")
	attributes, _ := getStringMap(subjectMap, "attributes")
	mfaVerified, _ := getBool(subjectMap, "mfa_verified")

	return &iampb.Subject{
		Id:          subjectID,
		TenantId:    subjectTenantID,
		Roles:       roles,
		Groups:      groups,
		Attributes:  attributes,
		MfaVerified: mfaVerified,
	}
}

// MFA Service handlers

// handleBeginMFAEnrollment handles BeginMFAEnrollment requests.
func (h *iamHandler) handleBeginMFAEnrollment(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleBeginMFAEnrollment", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	method, _ := getInt(reqMap, "method")

	pbReq := &iampb.BeginMFAEnrollmentRequest{
		TenantId: tenantID,
		UserId:   userID,
		Method:   iampb.MFAMethod(method),
	}

	resp, err := client.BeginEnrollment(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleBeginMFAEnrollment")
	}

	enrollment := &cli.MFAEnrollment{
		EnrollmentID:    resp.EnrollmentId,
		Secret:          resp.Secret,
		ProvisioningURI: resp.ProvisioningUri,
	}

	if resp.ExpiresAt != nil {
		enrollment.ExpiresAt = resp.ExpiresAt.AsTime()
	}

	return enrollment, nil
}

// handleCompleteMFAEnrollment handles CompleteMFAEnrollment requests.
func (h *iamHandler) handleCompleteMFAEnrollment(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCompleteMFAEnrollment", "invalid request type")
	}

	enrollmentID, _ := getString(reqMap, "enrollment_id")
	code, _ := getString(reqMap, "code")

	pbReq := &iampb.CompleteMFAEnrollmentRequest{
		EnrollmentId: enrollmentID,
		Code:         code,
	}

	resp, err := client.CompleteEnrollment(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCompleteMFAEnrollment")
	}

	return map[string]interface{}{
		"success":      resp.Success,
		"backup_codes": resp.BackupCodes,
	}, nil
}

// handleCancelMFAEnrollment handles CancelMFAEnrollment requests.
func (h *iamHandler) handleCancelMFAEnrollment(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCancelMFAEnrollment", "invalid request type")
	}

	enrollmentID, _ := getString(reqMap, "enrollment_id")

	pbReq := &iampb.CancelMFAEnrollmentRequest{
		EnrollmentId: enrollmentID,
	}

	resp, err := client.CancelEnrollment(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCancelMFAEnrollment")
	}

	return map[string]interface{}{"success": resp.Success}, nil
}

// handleBeginMFAChallenge handles BeginMFAChallenge requests.
func (h *iamHandler) handleBeginMFAChallenge(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleBeginMFAChallenge", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	sessionToken, _ := getString(reqMap, "session_token")

	pbReq := &iampb.BeginMFAChallengeRequest{
		TenantId:     tenantID,
		UserId:       userID,
		SessionToken: sessionToken,
	}

	resp, err := client.BeginChallenge(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleBeginMFAChallenge")
	}

	result := map[string]interface{}{
		"challenge_id": resp.ChallengeId,
		"method":       int(resp.Method),
	}

	if resp.ExpiresAt != nil {
		result["expires_at"] = resp.ExpiresAt.AsTime()
	}

	return result, nil
}

// handleVerifyMFAChallenge handles VerifyMFAChallenge requests.
func (h *iamHandler) handleVerifyMFAChallenge(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleVerifyMFAChallenge", "invalid request type")
	}

	challengeID, _ := getString(reqMap, "challenge_id")
	code, _ := getString(reqMap, "code")

	pbReq := &iampb.VerifyMFAChallengeRequest{
		ChallengeId: challengeID,
		Code:        code,
	}

	resp, err := client.VerifyChallenge(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleVerifyMFAChallenge")
	}

	result := map[string]interface{}{
		"success":       resp.Success,
		"session_token": resp.SessionToken,
	}

	if resp.VerifiedAt != nil {
		result["verified_at"] = resp.VerifiedAt.AsTime()
	}

	return result, nil
}

// handleVerifyMFACode handles VerifyMFACode requests.
func (h *iamHandler) handleVerifyMFACode(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleVerifyMFACode", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	code, _ := getString(reqMap, "code")

	pbReq := &iampb.VerifyMFACodeRequest{
		TenantId: tenantID,
		UserId:   userID,
		Code:     code,
	}

	resp, err := client.VerifyCode(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleVerifyMFACode")
	}

	return map[string]interface{}{"success": resp.Success}, nil
}

// handleGetMFAStatus handles GetMFAStatus requests.
func (h *iamHandler) handleGetMFAStatus(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetMFAStatus", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	pbReq := &iampb.GetMFAStatusRequest{
		TenantId: tenantID,
		UserId:   userID,
	}

	resp, err := client.GetStatus(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetMFAStatus")
	}

	status := &cli.MFAStatus{
		Enabled:              resp.Enabled,
		Method:               iampb.MFAMethod(resp.Method).String(),
		BackupCodesRemaining: int(resp.BackupCodesRemaining),
	}

	if resp.EnrolledAt != nil {
		t := resp.EnrolledAt.AsTime()
		status.EnrolledAt = &t
	}
	if resp.LastVerified != nil {
		t := resp.LastVerified.AsTime()
		status.LastVerified = &t
	}

	return status, nil
}

// handleDisableMFA handles DisableMFA requests.
func (h *iamHandler) handleDisableMFA(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleDisableMFA", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	pbReq := &iampb.DisableMFARequest{
		TenantId: tenantID,
		UserId:   userID,
	}

	resp, err := client.Disable(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleDisableMFA")
	}

	return map[string]interface{}{"success": resp.Success}, nil
}

// handleGenerateBackupCodes handles GenerateBackupCodes requests.
func (h *iamHandler) handleGenerateBackupCodes(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGenerateBackupCodes", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	pbReq := &iampb.GenerateBackupCodesRequest{
		TenantId: tenantID,
		UserId:   userID,
	}

	resp, err := client.GenerateBackupCodes(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGenerateBackupCodes")
	}

	now := time.Now()
	return &cli.BackupCodeStatus{
		RemainingCodes: len(resp.Codes),
		TotalCodes:     len(resp.Codes),
		GeneratedAt:    &now,
	}, nil
}

// handleVerifyBackupCode handles VerifyBackupCode requests.
func (h *iamHandler) handleVerifyBackupCode(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleVerifyBackupCode", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	code, _ := getString(reqMap, "code")

	pbReq := &iampb.VerifyBackupCodeRequest{
		TenantId: tenantID,
		UserId:   userID,
		Code:     code,
	}

	resp, err := client.VerifyBackupCode(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleVerifyBackupCode")
	}

	return map[string]interface{}{
		"success":         resp.Success,
		"remaining_codes": resp.RemainingCodes,
	}, nil
}

// handleGetBackupCodeStatus handles GetBackupCodeStatus requests.
func (h *iamHandler) handleGetBackupCodeStatus(ctx context.Context, client iampb.MFAServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetBackupCodeStatus", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	pbReq := &iampb.GetBackupCodeStatusRequest{
		TenantId: tenantID,
		UserId:   userID,
	}

	resp, err := client.GetBackupCodeStatus(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetBackupCodeStatus")
	}

	status := &cli.BackupCodeStatus{
		TotalCodes:     int(resp.TotalCodes),
		RemainingCodes: int(resp.RemainingCodes),
	}

	if resp.GeneratedAt != nil {
		t := resp.GeneratedAt.AsTime()
		status.GeneratedAt = &t
	}

	return status, nil
}
