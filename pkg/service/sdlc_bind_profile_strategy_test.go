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

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

const profileStrategyReviewerToken = "sdlc/reviewer/profile/token"

// aiNativeServiceBinding is the rig's binding with every link of the
// ai-native artifact chain on and the given strategy.
func aiNativeServiceBinding(rig *sdlcServiceRig, strategy string) *sdlc.ProjectBinding {
	rig.secrets.secrets[profileStrategyReviewerToken] = []byte("reviewer-token")
	b := rig.binding()
	b.Profile = sdlc.ProfileAINative
	b.Strategy = strategy
	b.Reviewer = sdlc.ReviewerConfig{Agent: serviceReviewerAgent, Login: "codex", TokenSecretRef: profileStrategyReviewerToken}
	b.Review.RequireIndependentReviewer = true
	b.Review.RequireGreenChecks = true
	b.MergeTrain.Disabled = false
	b.Readiness.RequireAcceptanceCriteria = true
	b.Readiness.SkipDependencies = false
	return b
}

func TestSDLCService_Bind_ProfileSuppliesTheDefaultStrategy(t *testing.T) {
	rig := newSDLCServiceRig(t)
	ctx := context.Background()
	if _, err := rig.svc.Bind(ctx, sdlcTestTenant, aiNativeServiceBinding(rig, ""), BindOptions{}); err != nil {
		t.Fatalf("an ai-native binding naming no strategy must bind: %v", err)
	}
	stored, err := rig.svc.Binding(ctx, sdlcTestTenant, sdlcTestProject)
	if err != nil {
		t.Fatalf("Binding: %v", err)
	}
	if stored.Strategy != sdlc.GitHubFlowName {
		t.Fatalf("stored strategy = %q, want %q", stored.Strategy, sdlc.GitHubFlowName)
	}
}

func TestSDLCService_Bind_ProfileRefusesAStrategyOutsideItsTwo(t *testing.T) {
	rig := newSDLCServiceRig(t)
	ctx := context.Background()
	_, err := rig.svc.Bind(ctx, sdlcTestTenant, aiNativeServiceBinding(rig, sdlc.GitFlowName), BindOptions{})
	var refused *sdlc.ProfileStrategyRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("Bind(gitflow) = %v, want a ProfileStrategyRefusedError", err)
	}
	if !errors.Is(err, sdlc.ErrInvalidInput) {
		t.Fatalf("errors.Is(%v, ErrInvalidInput) = false", err)
	}
	if stored, err := rig.svc.Binding(ctx, sdlcTestTenant, sdlcTestProject); err == nil {
		t.Fatalf("a refused bind stored a binding: %+v", stored)
	}
}

func TestSDLCService_Bind_NoProfileStillRequiresAStrategy(t *testing.T) {
	rig := newSDLCServiceRig(t)
	ctx := context.Background()
	b := rig.binding()
	b.Strategy = ""
	_, err := rig.svc.Bind(ctx, sdlcTestTenant, b, BindOptions{})
	var notRegistered *sdlc.StrategyNotRegisteredError
	if !errors.As(err, &notRegistered) {
		t.Fatalf("Bind(standard, no strategy) = %v, want a StrategyNotRegisteredError", err)
	}
}
