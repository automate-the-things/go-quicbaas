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

package embedded

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// callerPermissionCause is the detail of a failed decision, which no refusal
// carries.
const callerPermissionCause = "role store shard 7 is not answering"

// answeringService is a service whose decision for an identity is answer.
type answeringService struct {
	service.QuicBaaS
	answer func(ctx context.Context) error
}

func (s *answeringService) AuthorizeIdentity(ctx context.Context, _ *qrdbsdk.Identity, _, _ string) error {
	return s.answer(ctx)
}

// callerPermission asks svc for tenants:read for the identity svc-a and
// returns the answer as an embedded caller reads it.
func callerPermission(ctx context.Context, svc service.QuicBaaS) error {
	ctx = qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "svc-a", TenantID: "t1"})
	return classifyServiceError("quicbaas.IAM.App", "ValidateCredentials",
		requireCallerPermission(ctx, svc, "t1", "quicbaas.IAM.App", "ValidateCredentials", "tenants", "read"))
}

// requireRefusalClass checks the code of a refusal, that only a denial reads
// as one, and that the text does not hold the cause.
func requireRefusalClass(t *testing.T, err error, want sdkerrors.ErrorCode) {
	t.Helper()
	if err == nil || sdkerrors.Code(err) != want {
		t.Fatalf("got %v (%v), want a refusal with the code %v", err, sdkerrors.Code(err), want)
	}
	var denied *PermissionDeniedError
	if got := errors.As(err, &denied); got != (want == sdkerrors.CodeForbidden) {
		t.Errorf("reads as a permission denial: %v, for the code %v", got, want)
	}
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if strings.Contains(cause.Error(), callerPermissionCause) {
			t.Errorf("the refusal tells its cause: %v", cause)
		}
	}
}

// failedDecision wraps err with the detail of the store behind a decision.
func failedDecision(err error) error {
	return fmt.Errorf("%s: %w", callerPermissionCause, err)
}

func TestRequireCallerPermission_Allow(t *testing.T) {
	svc := &answeringService{answer: func(context.Context) error { return nil }}
	if err := callerPermission(context.Background(), svc); err != nil {
		t.Errorf("got %v, want no refusal", err)
	}
}

func TestRequireCallerPermission_Denial(t *testing.T) {
	for name, denial := range map[string]error{
		"role":   failedDecision(&qrdbsdk.PermissionDeniedError{}),
		"policy": failedDecision(&qrdbsdk.ABACPolicyDeniedError{}),
	} {
		t.Run(name, func(t *testing.T) {
			svc := &answeringService{answer: func(context.Context) error { return denial }}
			requireRefusalClass(t, callerPermission(context.Background(), svc), sdkerrors.CodeForbidden)
		})
	}
}

// TestRequireCallerPermission_NoSubject proves an identity that is nil or
// names no subject is denied by the transport itself: the service, which would
// allow it, is not asked.
func TestRequireCallerPermission_NoSubject(t *testing.T) {
	asked := false
	svc := &answeringService{answer: func(context.Context) error {
		asked = true
		return nil
	}}
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{TenantID: "t1"})
	err := classifyServiceError("quicbaas.IAM.App", "ValidateCredentials",
		requireCallerPermission(ctx, svc, "t1", "quicbaas.IAM.App", "ValidateCredentials", "tenants", "read"))
	requireRefusalClass(t, err, sdkerrors.CodeForbidden)
	if err := askAboutIdentity(context.Background(), svc, nil, "tenants", "read"); !isIdentityDenial(err) {
		t.Errorf("no identity: got %v, want a denial", err)
	}
	if asked {
		t.Error("the service was asked about an identity without a subject")
	}
}

func TestRequireCallerPermission_Cancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	svc := &answeringService{answer: func(ctx context.Context) error {
		cancel()
		return failedDecision(ctx.Err())
	}}
	err := callerPermission(ctx, svc)
	requireRefusalClass(t, err, sdkerrors.CodeCanceled)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want context.Canceled in the chain", err)
	}
}

func TestRequireCallerPermission_DeadlineExceeded(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	svc := &answeringService{answer: func(ctx context.Context) error { return failedDecision(ctx.Err()) }}
	err := callerPermission(ctx, svc)
	requireRefusalClass(t, err, sdkerrors.CodeTimeout)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want context.DeadlineExceeded in the chain", err)
	}
}

// TestRequireCallerPermission_NoDecision proves a decision that was not made
// is unavailable: a failing store, a timeout of the store's own while the
// caller still waits, and a service that cannot be asked.
func TestRequireCallerPermission_NoDecision(t *testing.T) {
	answers := func(err error) service.QuicBaaS {
		return &answeringService{answer: func(context.Context) error { return err }}
	}
	for name, svc := range map[string]service.QuicBaaS{
		"store failure":                answers(errors.New(callerPermissionCause)),
		"the store's own timeout":      answers(failedDecision(context.DeadlineExceeded)),
		"no authorizer":                answers(&identityDeciderMissingError{}),
		"service that cannot be asked": &mockQuicBaaSForApps{},
	} {
		t.Run(name, func(t *testing.T) {
			requireRefusalClass(t, callerPermission(context.Background(), svc), sdkerrors.CodeUnavailable)
		})
	}
}
