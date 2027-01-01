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

package api

import (
	stderrors "errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	quicbaaserrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

func TestConvertSDLCError_OversizedSlotAppendIsInvalidArgument(t *testing.T) {
	err := convertSDLCError(&orchestration.PromptAppendTooLargeError{Field: "worker_prompt_append", Size: 70000, Limit: orchestration.MaxPromptAppendBytes})
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Fatalf("code = %s (%v), want InvalidArgument", got, err)
	}
}

func TestConvertSDLCError_AnUnknownAgentIsNotFound(t *testing.T) {
	if got := status.Code(convertSDLCError(&orchestration.UnknownAgentError{ID: "a"})); got != codes.NotFound {
		t.Fatalf("code = %s, want NotFound", got)
	}
}

// The module answers a reference error as every core converter does
// (TestReferenceErrorsMapOnEveryConverter in pkg/api/grpc).
func TestConvertSDLCError_ReferenceErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		code    codes.Code
		message string
	}{
		{"not found", &quicbaaserrors.ReferenceNotFoundError{Field: "default_workflow", Kind: quicbaaserrors.ReferenceKindWorkflow, Ref: "sdlc"},
			codes.InvalidArgument, `default_workflow: workflow "sdlc" does not exist`},
		{"unavailable", &quicbaaserrors.ReferenceUnavailableError{Field: "tenant_id", Kind: quicbaaserrors.ReferenceKindTenant, Ref: "acme", Err: stderrors.New("barrier sealed")},
			codes.Unavailable, `tenant_id: tenant "acme" cannot be verified: barrier sealed`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, ok := status.FromError(convertSDLCError(tc.err))
			if !ok || st.Code() != tc.code || st.Message() != tc.message {
				t.Fatalf("status = %v, want %v %q", st, tc.code, tc.message)
			}
		})
	}
}
