//go:build integration

package iaccontract

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// policyRules and policyRulesUpdated are what the engine stores of a rule:
// name, effect, priority, the action and resource patterns, and the
// conditions as when and unless.
var (
	policyRules = []iam.Rule{{
		Name: "allow-read", Effect: iam.EffectAllow, Priority: 5,
		Actions:   []iam.ActionMatcher{{Pattern: "read"}},
		Resources: []iam.ResourceMatcher{{Pattern: "keys/**"}},
		When:      []iam.RuleCondition{{Expression: "subject.attributes.department == 'engineering'"}},
		Unless:    []iam.RuleCondition{{Expression: "resource.attributes.locked == true"}},
	}}
	policyRulesUpdated = []iam.Rule{{
		Name: "deny-write", Effect: iam.EffectDeny, Priority: 7,
		Actions:   []iam.ActionMatcher{{Pattern: "write"}},
		Resources: []iam.ResourceMatcher{{Pattern: "keys/locked/**"}},
		When:      []iam.RuleCondition{{Expression: "subject.attributes.department == 'operations'"}},
		Unless:    []iam.RuleCondition{{Expression: "resource.attributes.archived == true"}},
	}}
)

var policyKind = Kind{
	Name:          "policy",
	Request:       reflect.TypeOf(iam.CreatePolicyRequest{}),
	UpdateRequest: reflect.TypeOf(iam.UpdatePolicyRequest{}),
	Read:          reflect.TypeOf(iam.Policy{}),
	Noun:          "iam policy",
	Scope:         "TenantID",
	IDPath:        "Name",
	Fields: []Field{
		{Name: "Name", Value: Name},
		{Name: "Description", Value: "iac policy", Update: "iac policy updated"},
		// Enabled is a plain bool on create, so false is indistinguishable
		// from unset and cannot be refused; true is the stored state.
		{Name: "Enabled", Value: true, Update: true},
		{Name: "Priority", Value: 10, Update: 20},
		{Name: "Rules", Value: policyRules, Update: policyRulesUpdated},
		{Name: "Effect", Value: iam.EffectDeny, Update: iam.EffectDeny, Refuse: []any{iam.EffectAllow}},
		{Name: "Labels", Value: map[string]string{"team": "a"}, Update: map[string]string{"team": "b"}},
		{Name: "Targets", Refuse: []any{[]iam.Target{{Actions: []string{"read"}}}}},
		{Name: "Conditions", Refuse: []any{[]iam.Condition{{Key: "ip", Value: "10.0.0.1"}}}},
		{Name: "SpecYAML", Skip: "the document form of the fields above; the table writes the fields and the CLI renders them as the document"},
	},
	ReadOnly:    []string{"Version", "CreatedAt", "UpdatedAt", "CreatedBy", "UpdatedBy", "LoadError"},
	ReplaceOnly: []string{"Name"},
	UpdateOnly: map[string]string{
		"Version": "policies are not versioned; a non-zero version is refused before dispatch",
	},
	// The engine stores of a rule its name, effect, priority, the action and
	// resource patterns, and its conditions as when and unless, so the table
	// sets nothing else in a rule. A condition that nests and, or or not is
	// refused by the server, so the table sets flat expressions only. Rule
	// subjects and key and value conditions are refused on every transport.
	// The other fields are refused by the REST, gRPC and MCP transports;
	// the embedded transport drops them without refusing them.
	ElementSkip: map[string]string{
		"Rules[].Subjects":               "refused: the engine selects subjects once per policy (spec.subjects), not per rule",
		"Rules[].Conditions":             "refused: the engine stores a rule's conditions as when and unless, not as key and value conditions",
		"Rules[].When[].And":             "refused: the server refuses a nested condition (and, or or not); a condition is one expression",
		"Rules[].When[].Or":              "refused: the server refuses a nested condition (and, or or not); a condition is one expression",
		"Rules[].When[].Not":             "refused: the server refuses a nested condition (and, or or not); a condition is one expression",
		"Rules[].Unless[].And":           "refused: the server refuses a nested condition (and, or or not); a condition is one expression",
		"Rules[].Unless[].Or":            "refused: the server refuses a nested condition (and, or or not); a condition is one expression",
		"Rules[].Unless[].Not":           "refused: the server refuses a nested condition (and, or or not); a condition is one expression",
		"Rules[].Description":            "not stored: the engine's rule has no description; refused on every transport",
		"Rules[].Actions[].Negate":       "not stored: the engine's rule holds action patterns only; refused on every transport",
		"Rules[].Resources[].Type":       "not stored: the engine's rule holds resource patterns only; refused on every transport",
		"Rules[].Resources[].Attributes": "not stored: the engine's rule holds resource patterns only; refused on every transport",
		"Rules[].Resources[].Negate":     "not stored: the engine's rule holds resource patterns only; refused on every transport",
	},
	CLI: CLIOps{
		Create: func(t *testing.T, tenant string, req any) []string {
			return []string{"iam", "policy", "apply", "-f", writePolicyFile(t, tenant, req.(*iam.CreatePolicyRequest)), "--output", "json"}
		},
		Update: func(t *testing.T, tenant, _ string, req any) []string {
			return []string{"iam", "policy", "update", "-f", writePolicyFile(t, tenant, req.(*iam.CreatePolicyRequest)), "--output", "json"}
		},
		Get: func(tenant, id string) []string {
			return []string{"iam", "policy", "get", id, "--tenant", tenant, "--output", "json"}
		},
		GetByName: func(tenant, name string) []string {
			return []string{"iam", "policy", "get", name, "--tenant", tenant, "--output", "json"}
		},
		Delete: func(tenant, id string) []string {
			return []string{"iam", "policy", "delete", id, "--tenant", tenant, "--yes"}
		},
		Skip:       []cli.Transport{cli.TransportQUIC},
		SkipReason: "the IAM CLI verbs do not run on QUIC (cli.iamTransportsToSkip)",
		// A policy write needs tenants:create, which only the system admin
		// holds, so the runner writes policies as the system admin.
		SystemAdminWrites: true,
	},
	SDK: SDKOps{
		Create: func(ctx context.Context, c quicbaas.Client, tenant string, req any) (any, error) {
			return c.Identity().IAM().Policy().Create(ctx, tenant, req.(*iam.CreatePolicyRequest))
		},
		Get: func(ctx context.Context, c quicbaas.Client, tenant, id string) (any, error) {
			return c.Identity().IAM().Policy().Get(ctx, tenant, id)
		},
		GetByName: func(ctx context.Context, c quicbaas.Client, tenant, name string) (any, error) {
			return c.Identity().IAM().Policy().Get(ctx, tenant, name)
		},
		Update: func(ctx context.Context, c quicbaas.Client, tenant, id string, req any) (any, error) {
			return c.Identity().IAM().Policy().Update(ctx, tenant, id, req.(*iam.UpdatePolicyRequest))
		},
		Delete: func(ctx context.Context, c quicbaas.Client, tenant, id string) error {
			return c.Identity().IAM().Policy().Delete(ctx, tenant, id)
		},
		RefusedField: func(err error) string {
			var refused *embedded.UnsupportedPolicyFieldError
			if errors.As(err, &refused) {
				return refused.Field
			}
			return ""
		},
	},
}

// writePolicyFile renders req as the policy document the CLI takes and
// returns its path. Only what the engine stores is rendered, a rule's
// conditions among it as when and unless; the table refuses the rest through
// the SDK.
func writePolicyFile(t *testing.T, tenant string, req *iam.CreatePolicyRequest) string {
	t.Helper()
	rules := make([]map[string]any, 0, len(req.Rules))
	for _, r := range req.Rules {
		effect := "deny"
		if r.Effect == iam.EffectAllow {
			effect = "allow"
		}
		var actions, resources []string
		for _, a := range r.Actions {
			actions = append(actions, a.Pattern)
		}
		for _, res := range r.Resources {
			resources = append(resources, res.Pattern)
		}
		rule := map[string]any{
			"name": r.Name, "effect": effect, "priority": r.Priority,
			"actions": actions, "resources": resources,
		}
		if when := policyConditionList(r.When); len(when) > 0 {
			rule["when"] = when
		}
		if unless := policyConditionList(r.Unless); len(unless) > 0 {
			rule["unless"] = unless
		}
		rules = append(rules, rule)
	}
	doc := map[string]any{
		"apiVersion": "abac.quicbaas.io/v1",
		"kind":       "Policy",
		"metadata": map[string]any{
			"name": req.Name, "tenant": tenant, "description": req.Description,
			"labels": req.Labels, "priority": req.Priority,
		},
		"spec": map[string]any{
			"subjects": map[string]any{"authenticated": true},
			"rules":    rules,
		},
	}
	data, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatalf("render policy document: %v", err)
	}
	path := filepath.Join(t.TempDir(), "policy-"+strconv.Itoa(len(data))+".yaml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write policy document: %v", err)
	}
	return path
}

// policyConditionList renders conditions as the policy document gives them: a
// list of maps with the key expression.
func policyConditionList(conds []iam.RuleCondition) []map[string]any {
	out := make([]map[string]any, 0, len(conds))
	for _, c := range conds {
		out = append(out, map[string]any{"expression": c.Expression})
	}
	return out
}
