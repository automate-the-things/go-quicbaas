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

package grpc

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/policy/admission"
)

// A task-bound job naming another project than the task's is the caller's to
// correct, even wrapped in an AgentServiceError.
func TestConvertOrchestratorError_TaskProjectMismatchIsInvalidArgument(t *testing.T) {
	err := convertOrchestratorError(&orchestration.AgentServiceError{Sentinel: orchestration.ErrTaskProjectMismatch, Message: "job project p2 differs"})
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Fatalf("code = %s (%v), want InvalidArgument", got, err)
	}
}

// A closed intake policy and a parked project are deliberate refusals:
// FailedPrecondition with the reason, never Internal.
func TestConvertOrchestratorError_IntakeRefusalIsFailedPrecondition(t *testing.T) {
	for _, in := range []error{
		&admission.RefusedError{TenantID: "t1", ProjectID: "p1", Reason: "intake closed"},
		&orchestration.ProjectParkedError{ProjectID: "p1"},
	} {
		err := convertOrchestratorError(in)
		if got := status.Code(err); got != codes.FailedPrecondition {
			t.Fatalf("%T: code = %s (%v), want FailedPrecondition", in, got, err)
		}
	}
}

func TestConvertOrchestratorError_OversizedPromptAppendIsInvalidArgument(t *testing.T) {
	err := convertOrchestratorError(&orchestration.PromptAppendTooLargeError{Field: "prompt_append", Size: 70000, Limit: orchestration.MaxPromptAppendBytes})
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Fatalf("code = %s (%v), want InvalidArgument", got, err)
	}
}

func TestConvertSDLCError_OversizedSlotAppendIsInvalidArgument(t *testing.T) {
	err := convertSDLCError(&orchestration.PromptAppendTooLargeError{Field: "worker_prompt_append", Size: 70000, Limit: orchestration.MaxPromptAppendBytes})
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Fatalf("code = %s (%v), want InvalidArgument", got, err)
	}
}

func TestConvertOrchestratorError_AnAgentOverBudgetIsResourceExhausted(t *testing.T) {
	err := convertOrchestratorError(&orchestration.AgentSpendExhaustedError{AgentID: "a", Window: "daily", Axis: "tokens", Used: 2, Limit: 1})
	if got := status.Code(err); got != codes.ResourceExhausted {
		t.Fatalf("code = %s (%v), want ResourceExhausted", got, err)
	}
	if got := status.Code(convertOrchestratorError(&orchestration.AgentSpendUndecidableError{AgentID: "a"})); got != codes.Unavailable {
		t.Fatalf("an unchecked limit = %s, want Unavailable", got)
	}
}

// A fleet refusing a spawn on health or capacity is answered as an exhausted
// Agent pool is, on every transport.
func TestConvertOrchestratorError_AFleetCapacityRefusalIsResourceExhausted(t *testing.T) {
	refused := &orchestration.FleetCapacityRefusedError{
		Backend:  "claude",
		Refusals: []orchestration.FleetNodeRefusal{{NodeID: "n1", Host: "h1", Reason: orchestration.FleetAdmissionNoRoom}},
	}
	if got := status.Code(convertOrchestratorError(refused)); got != codes.ResourceExhausted {
		t.Fatalf("code = %s, want ResourceExhausted", got)
	}
	if got := status.Code(convertOrchestratorError(orchestration.ErrAgentPoolExhausted)); got != codes.ResourceExhausted {
		t.Fatalf("an exhausted pool = %s, want the same ResourceExhausted", got)
	}
}

// A task-bound start naming another project than the task's is the caller's
// to correct: InvalidArgument, not Internal (gRPC and Unix share this path).
func TestConvertOrchestratorError_ATaskProjectMismatchIsInvalidArgument(t *testing.T) {
	err := convertOrchestratorError(&orchestration.AgentServiceError{Sentinel: orchestration.ErrTaskProjectMismatch, Message: "job project p2 differs"})
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Fatalf("code = %s (%v), want InvalidArgument", got, err)
	}
}

// A closed intake policy and a parked project are deliberate refusals:
// FailedPrecondition, which a client can tell apart from a server fault.
func TestConvertOrchestratorError_AClosedIntakeIsFailedPrecondition(t *testing.T) {
	for name, err := range map[string]error{
		"intake policy": &admission.RefusedError{TenantID: "t1", ProjectID: "p1", Reason: "intake closed"},
		"parked":        &orchestration.ProjectParkedError{ProjectID: "p1"},
		"wrapped":       &orchestration.AgentServiceError{Sentinel: orchestration.ErrProjectParked, Message: "p1"},
	} {
		if got := status.Code(convertOrchestratorError(err)); got != codes.FailedPrecondition {
			t.Errorf("%s: code = %s, want FailedPrecondition", name, got)
		}
	}
}
