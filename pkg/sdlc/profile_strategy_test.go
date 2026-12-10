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

package sdlc

import (
	"errors"
	"slices"
	"testing"
)

func TestProfile_ResolveStrategy(t *testing.T) {
	cases := []struct {
		name    string
		profile SDLCProfile
		in      string
		want    string
		refused bool
	}{
		{"ai-native blank takes github-flow", ProfileAINative, "", GitHubFlowName, false},
		{"ai-native keeps trunk-based", ProfileAINative, TrunkBasedName, TrunkBasedName, false},
		{"ai-native keeps github-flow", ProfileAINative, GitHubFlowName, GitHubFlowName, false},
		{"ai-native refuses gitflow", ProfileAINative, GitFlowName, "", true},
		{"standard blank stays blank", ProfileStandard, "", "", false},
		{"standard keeps gitflow", ProfileStandard, GitFlowName, GitFlowName, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.profile.ResolveStrategy(tc.in)
			if !tc.refused {
				if err != nil || got != tc.want {
					t.Fatalf("ResolveStrategy(%q) = %q, %v; want %q, nil", tc.in, got, err, tc.want)
				}
				return
			}
			var refused *ProfileStrategyRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("ResolveStrategy(%q) = %q, %v; want a ProfileStrategyRefusedError", tc.in, got, err)
			}
			if refused.Profile != tc.profile || refused.Strategy != tc.in {
				t.Fatalf("refusal = %+v, want profile %q strategy %q", refused, tc.profile, tc.in)
			}
			if !slices.Equal(refused.Admitted, []string{GitHubFlowName, TrunkBasedName}) {
				t.Fatalf("refusal admits %v, want [%s %s]", refused.Admitted, GitHubFlowName, TrunkBasedName)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("errors.Is(%v, ErrInvalidInput) = false", err)
			}
		})
	}
}

func TestSDLCProfile_AINativeRefusesGitflowAtValidate(t *testing.T) {
	b := aiNativeBinding()
	b.Strategy = GitFlowName
	err := b.Validate()
	var refused *ProfileStrategyRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("Validate() = %v, want a ProfileStrategyRefusedError", err)
	}
	if refused.Strategy != GitFlowName || refused.Profile != ProfileAINative {
		t.Fatalf("refusal = %+v, want ai-native refusing gitflow", refused)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("errors.Is(%v, ErrInvalidInput) = false", err)
	}
}

func TestSDLCProfile_AINativeAcceptsTrunkBasedAtValidate(t *testing.T) {
	b := aiNativeBinding()
	b.Strategy = TrunkBasedName
	if err := b.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}
