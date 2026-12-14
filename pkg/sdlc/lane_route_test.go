package sdlc

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

func lrCatalogue() orchestration.AgentCatalogue {
	coder := func(id, backend, model, effort string) orchestration.Agent {
		return orchestration.Agent{
			ID: id, Name: id, Roles: []orchestration.AgentRole{orchestration.AgentRoleCoding},
			Backend: backend, Model: model, ReasoningEffort: effort,
		}
	}
	return orchestration.AgentCatalogue{
		Agents: map[string]orchestration.Agent{
			"default":  coder("default", "claude", "sonnet", ""),
			"security": coder("security", "claude", "opus", "high"),
			"small":    coder("small", "codex", "mini", "low"),
			"local":    coder("local", "codex", "qwen", "medium"),
			"reviewer": {ID: "reviewer", Name: "reviewer", Roles: []orchestration.AgentRole{orchestration.AgentRoleReview}, Backend: "claude", Model: "opus"},
		},
		Pools: map[string]orchestration.AgentPool{
			"cheap": {ID: "cheap", Name: "cheap", Agents: []string{"local", "small"}},
		},
	}
}

func TestSF_LN_01_RouteLaneChoosesAgentByLabelsAndSize(t *testing.T) {
	binding := &ProjectBinding{Worker: orchestration.AgentRefTo("default")}
	routing := LaneRouting{SizeLabelPrefix: "size/", Routes: []LaneRoute{
		{Labels: []string{"security"}, Agent: orchestration.AgentRefTo("security")},
		{Labels: []string{"docs"}, SizeClass: "s", Agent: orchestration.PoolRefTo("cheap")},
		{SizeClass: "s", Agent: orchestration.AgentRefTo("small")},
	}}
	tests := []struct {
		name      string
		routing   LaneRouting
		labels    []string
		wantAgent string
		wantModel string
		wantSize  string
		wantRule  int
		wantErr   bool
	}{
		{name: "label rule wins over default", routing: routing, labels: []string{"bug", "security"}, wantAgent: "security", wantModel: "opus", wantRule: 0},
		{name: "size-class rule", routing: routing, labels: []string{"size/s"}, wantAgent: "small", wantModel: "mini", wantSize: "s", wantRule: 2},
		{name: "first matching rule wins", routing: routing, labels: []string{"security", "size/s"}, wantAgent: "security", wantModel: "opus", wantSize: "s", wantRule: 0},
		{name: "pool resolves to its first member", routing: routing, labels: []string{"docs", "size/s"}, wantAgent: "local", wantModel: "qwen", wantSize: "s", wantRule: 1},
		{name: "label rule needs its size class", routing: routing, labels: []string{"docs", "size/l"}, wantAgent: "default", wantModel: "sonnet", wantSize: "l", wantRule: -1},
		{name: "no match falls back to the worker", routing: routing, labels: []string{"feature"}, wantAgent: "default", wantModel: "sonnet", wantRule: -1},
		{name: "custom size prefix", routing: LaneRouting{SizeLabelPrefix: "sz:", Routes: routing.Routes}, labels: []string{"sz:s"}, wantAgent: "small", wantModel: "mini", wantSize: "s", wantRule: 2},
		{name: "unknown agent refused", routing: LaneRouting{SizeLabelPrefix: "size/", Routes: []LaneRoute{{Agent: orchestration.AgentRefTo("ghost")}}}, wantErr: true},
		{name: "unknown pool refused", routing: LaneRouting{SizeLabelPrefix: "size/", Routes: []LaneRoute{{Agent: orchestration.PoolRefTo("ghost")}}}, wantErr: true},
		{name: "non-coding agent refused", routing: LaneRouting{SizeLabelPrefix: "size/", Routes: []LaneRoute{{Agent: orchestration.AgentRefTo("reviewer")}}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := RouteLane(lrCatalogue(), binding, tt.routing, OpenIssue{Number: 1, Labels: tt.labels})
			if tt.wantErr {
				if err == nil {
					t.Fatalf("choice = %+v, want a refusal", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Agent.ID != tt.wantAgent || got.Agent.Model != tt.wantModel || got.SizeClass != tt.wantSize || got.Rule != tt.wantRule {
				t.Fatalf("choice = agent %s model %s size %q rule %d, want %s %s %q %d",
					got.Agent.ID, got.Agent.Model, got.SizeClass, got.Rule, tt.wantAgent, tt.wantModel, tt.wantSize, tt.wantRule)
			}
		})
	}

	t.Run("no worker and no match refused", func(t *testing.T) {
		if _, err := RouteLane(lrCatalogue(), &ProjectBinding{}, LaneRouting{SizeLabelPrefix: "size/"}, OpenIssue{Number: 1}); err == nil {
			t.Fatal("want a refusal when nothing routes the issue")
		}
	})

	t.Run("validate", func(t *testing.T) {
		for name, r := range map[string]LaneRouting{
			"blank size prefix": {Routes: routing.Routes},
			"space size prefix": {SizeLabelPrefix: " ", Routes: routing.Routes},
			"empty route agent": {SizeLabelPrefix: "size/", Routes: []LaneRoute{{Labels: []string{"bug"}}}},
			"blank label":       {SizeLabelPrefix: "size/", Routes: []LaneRoute{{Labels: []string{" "}, Agent: orchestration.AgentRefTo("small")}}},
			"agent and pool":    {SizeLabelPrefix: "size/", Routes: []LaneRoute{{Agent: orchestration.AgentRef{AgentID: "small", PoolID: "cheap"}}}},
		} {
			if err := r.Validate(); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
			}
		}
		if err := routing.Validate(); err != nil {
			t.Fatalf("valid routing refused: %v", err)
		}
	})
}
