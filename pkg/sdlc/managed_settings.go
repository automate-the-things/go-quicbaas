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

package sdlc

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// Bounds on a managed settings policy.
const (
	// MaxManagedDenyRules is the most deny rules one project states.
	MaxManagedDenyRules = 256
	// MaxManagedRuleBytes is the longest one deny rule may be.
	MaxManagedRuleBytes = 1024
	// MaxManagedSettingsBytes is the longest the rendered document may be:
	// what a session can still be started with.
	MaxManagedSettingsBytes = orchestration.MaxManagedSettingsBytes
)

// managedRuleTool is the tool part of a Claude Code permission rule: a tool
// name such as Bash, Read or WebFetch, or an MCP name such as
// mcp__serena__find_symbol.
var managedRuleTool = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// ManagedSettingsPolicy is what a project's agent sessions are never allowed
// to do, whatever the repository under work or the session's own grant says:
// the worker's, the reviewer's and triage's.
//
// THE POLICY IS THE PROJECT'S, NOT THE REPOSITORY'S. A checkout may carry its
// own .claude/settings.json, and the agent may edit it; the policy reaches the
// session as a --settings document the engine renders at spawn, outside the
// checkout and outside the agent's configuration directory, so a change made
// in the work cannot widen what the work may do.
//
// DENY ONLY. Claude Code unions permission rules across every settings source
// and a deny rule wins over an allow rule, so a deny list composes with the
// grant the engine already states per isolation; an allow list here would
// quietly widen a host session past what the operator allowed.
//
// CLAUDE CODE ONLY. The document is handed to the backends that read Claude
// Code settings (orchestration.ManagedSettingsArgs); another CLI is spawned
// without it, because the flag would kill it at exec.
type ManagedSettingsPolicy struct {
	// Deny are Claude Code permission rules every agent session of the
	// project is refused: "Tool" or "Tool(specifier)", for example
	// "Read(./.env)", "Bash(curl *)" or "WebFetch". Empty denies nothing
	// beyond the engine's own grant.
	Deny []string `json:"deny,omitempty"`
}

// Enabled reports whether the policy states any rule.
func (p ManagedSettingsPolicy) Enabled() bool {
	return len(p.Deny) > 0
}

// Validate refuses a rule that is not a Claude Code permission rule, a rule
// stated twice, more rules than MaxManagedDenyRules, and rules whose rendered
// document is longer than MaxManagedSettingsBytes. The document is measured
// as it is handed over, because escaping makes it longer than its rules.
func (p ManagedSettingsPolicy) Validate() error {
	if len(p.Deny) > MaxManagedDenyRules {
		return &InvalidInputError{
			Field:   "managed_settings.deny",
			Message: fmt.Sprintf("states %d rules; at most %d", len(p.Deny), MaxManagedDenyRules),
		}
	}
	seen := make(map[string]bool, len(p.Deny))
	for i, rule := range p.Deny {
		field := fmt.Sprintf("managed_settings.deny[%d]", i)
		rule = strings.TrimSpace(rule)
		if msg := managedRuleProblem(rule); msg != "" {
			return &InvalidInputError{Field: field, Message: msg}
		}
		if seen[rule] {
			return &InvalidInputError{Field: field, Message: fmt.Sprintf("%q is stated twice", rule)}
		}
		seen[rule] = true
	}
	doc, err := RenderManagedSettings(p)
	if err != nil {
		return err
	}
	if len(doc) > MaxManagedSettingsBytes {
		return &InvalidInputError{
			Field: "managed_settings.deny",
			Message: fmt.Sprintf("renders to %d bytes; a session starts with at most %d",
				len(doc), MaxManagedSettingsBytes),
		}
	}
	return nil
}

// managedRuleProblem says what is wrong with one trimmed rule, or "".
func managedRuleProblem(rule string) string {
	const form = `must be a Claude Code permission rule, "Tool" or "Tool(specifier)"`
	switch {
	case rule == "":
		return "is empty; " + form
	case len(rule) > MaxManagedRuleBytes:
		return fmt.Sprintf("is %d bytes; at most %d", len(rule), MaxManagedRuleBytes)
	case strings.IndexFunc(rule, unicode.IsControl) >= 0:
		return "holds a control character; " + form
	}
	tool, spec, hasSpec := strings.Cut(rule, "(")
	if !managedRuleTool.MatchString(tool) {
		return form
	}
	if hasSpec && (!strings.HasSuffix(spec, ")") || strings.TrimSpace(strings.TrimSuffix(spec, ")")) == "") {
		return form
	}
	return ""
}

// managedSettingsDocument is the subset of the Claude Code settings schema a
// managed policy renders.
type managedSettingsDocument struct {
	Permissions managedSettingsPermissions `json:"permissions"`
}

// managedSettingsPermissions is the permissions block of the document.
type managedSettingsPermissions struct {
	Deny []string `json:"deny"`
}

// RenderManagedSettings is the Claude Code settings document a session runs
// under for the policy, compact so it travels as one argument, or nil when
// the policy states nothing.
func RenderManagedSettings(policy ManagedSettingsPolicy) (json.RawMessage, error) {
	if !policy.Enabled() {
		return nil, nil
	}
	deny := make([]string, 0, len(policy.Deny))
	for _, rule := range policy.Deny {
		deny = append(deny, strings.TrimSpace(rule))
	}
	doc, err := json.Marshal(managedSettingsDocument{Permissions: managedSettingsPermissions{Deny: deny}})
	if err != nil {
		return nil, fmt.Errorf("render managed settings: %w", err)
	}
	return doc, nil
}

// applyManagedSettings puts the policy's document on a spawn request; the
// orchestration layer hands it to the CLI once the backend is known.
func applyManagedSettings(req *orchestration.SpawnSessionRequest, policy ManagedSettingsPolicy) error {
	doc, err := RenderManagedSettings(policy)
	if err != nil {
		return err
	}
	req.ManagedSettings = doc
	return nil
}
