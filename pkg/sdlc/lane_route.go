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
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// LaneRoute is one rule of a lane routing table (SF-LN-01). It matches an
// issue that carries every label in Labels and, when SizeClass is set, whose
// size class equals it. Agent is who works a matching issue: one Agent or a
// pool, resolved through the project's Agent catalogue, so the backend, model
// and reasoning effort come from the Agent and not from the rule.
type LaneRoute struct {
	Labels    []string               `json:"labels,omitempty"`
	SizeClass string                 `json:"size_class,omitempty"`
	Agent     orchestration.AgentRef `json:"agent"`
}

// matches reports whether the rule applies to an issue with the given labels
// and size class. A rule with no labels and no size class matches every issue.
func (r LaneRoute) matches(labels map[string]bool, sizeClass string) bool {
	for _, label := range r.Labels {
		if !labels[strings.TrimSpace(label)] {
			return false
		}
	}
	want := strings.TrimSpace(r.SizeClass)
	return want == "" || want == sizeClass
}

// LaneRouting is a lane routing table (SF-LN-01): rules tried in order, the
// first that matches wins; an issue no rule matches goes to the binding's
// Worker. Its size-label prefix is configuration with no built-in default
// (plan 2360 line 34: caps and thresholds are configuration, never constants
// in code).
type LaneRouting struct {
	// SizeLabelPrefix is the label prefix the size class is read from:
	// with "size/", the label "size/m" is size class "m". Required.
	SizeLabelPrefix string `json:"size_label_prefix"`

	// Routes are the rules, most specific first.
	Routes []LaneRoute `json:"routes,omitempty"`
}

// Validate refuses a routing table without a size-label prefix (there is no
// default: plan 2360 line 34), whose rule names no Agent, with a malformed
// Agent reference, or with a blank label.
func (r LaneRouting) Validate() error {
	if strings.TrimSpace(r.SizeLabelPrefix) == "" {
		return &InvalidInputError{
			Field:   "lanes.routing.size_label_prefix",
			Message: "is required: a project's size-label prefix has no default",
		}
	}
	for i, route := range r.Routes {
		field := "lanes.routing.routes[" + strconv.Itoa(i) + "]"
		if err := orchestration.RequireAgentRef(route.Agent, field+".agent"); err != nil {
			return &InvalidInputError{Field: field + ".agent", Message: err.Error()}
		}
		for j, label := range route.Labels {
			if strings.TrimSpace(label) == "" {
				return &InvalidInputError{
					Field:   field + ".labels[" + strconv.Itoa(j) + "]",
					Message: "a blank label matches nothing; remove it",
				}
			}
		}
	}
	return nil
}

// SizeClassOf returns the size class the labels carry: the suffix of the first
// label with the size prefix, or empty when none has it. A routing without a
// prefix reads no size class: Validate refuses it, and nothing stands in.
func (r LaneRouting) SizeClassOf(labels []string) string {
	prefix := strings.TrimSpace(r.SizeLabelPrefix)
	if prefix == "" {
		return ""
	}
	for _, label := range labels {
		label = strings.TrimSpace(label)
		if strings.HasPrefix(label, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(label, prefix))
		}
	}
	return ""
}

// LaneRouteChoice is who works an issue and why.
type LaneRouteChoice struct {
	// Ref is the reference the choice came from: the matching rule's Agent,
	// or the binding's Worker.
	Ref orchestration.AgentRef `json:"ref"`

	// Agent is the first Agent Ref resolves to (a pool's first member).
	Agent orchestration.Agent `json:"agent"`

	// SizeClass is the issue's size class, empty when it carries none.
	SizeClass string `json:"size_class,omitempty"`

	// Rule is the index of the matching rule; -1 is the binding's Worker.
	Rule int `json:"rule"`
}

// RouteLane chooses the Agent that works issue (SF-LN-01): the first rule of
// routing that matches the issue's labels and size class, else the binding's
// Worker. The reference is refused when it names nothing defined or an Agent
// that does not declare the coding role.
func RouteLane(catalogue orchestration.AgentCatalogue, binding *ProjectBinding, routing LaneRouting, issue OpenIssue) (LaneRouteChoice, error) {
	if binding == nil {
		return LaneRouteChoice{}, &InvalidInputError{Field: "binding", Message: "required"}
	}
	labels := make(map[string]bool, len(issue.Labels))
	for _, label := range issue.Labels {
		labels[strings.TrimSpace(label)] = true
	}
	choice := LaneRouteChoice{Ref: binding.Worker, SizeClass: routing.SizeClassOf(issue.Labels), Rule: -1}
	field := "binding.worker"
	for i, route := range routing.Routes {
		if route.matches(labels, choice.SizeClass) {
			choice.Ref, choice.Rule = route.Agent, i
			field = "lanes.routing.routes[" + strconv.Itoa(i) + "].agent"
			break
		}
	}
	if err := orchestration.RequireAgentRef(choice.Ref, field); err != nil {
		return LaneRouteChoice{}, err
	}
	if err := catalogue.CheckRef(choice.Ref, field, orchestration.AgentRoleCoding); err != nil {
		return LaneRouteChoice{}, err
	}
	candidates, err := catalogue.Candidates(choice.Ref)
	if err != nil {
		return LaneRouteChoice{}, err
	}
	if len(candidates) == 0 {
		return LaneRouteChoice{}, &InvalidInputError{Field: field, Message: "resolves to no agent"}
	}
	choice.Agent = candidates[0]
	return choice, nil
}
