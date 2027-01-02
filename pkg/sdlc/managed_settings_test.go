//go:build codec_json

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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// testDeny is the deny list the seat tests bind.
var testDeny = []string{"Read(./.env)", "Bash(curl *)", "WebFetch"}

// TestManagedSettingsPolicy_Validate: a rule is a Claude Code permission
// rule, stated once, and a policy is bounded.
func TestManagedSettingsPolicy_Validate(t *testing.T) {
	tooMany := make([]string, MaxManagedDenyRules+1)
	for i := range tooMany {
		tooMany[i] = "Bash(tool" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + ")"
	}
	cases := map[string]struct {
		deny  []string
		field string
	}{
		"none":               {nil, ""},
		"rules":              {testDeny, ""},
		"mcp tool":           {[]string{"mcp__serena__find_symbol", "mcp__my-server"}, ""},
		"padded":             {[]string{"  Read(./secrets/**)  "}, ""},
		"empty":              {[]string{"Read(./.env)", " "}, "managed_settings.deny[1]"},
		"unclosed":           {[]string{"Bash(curl *"}, "managed_settings.deny[0]"},
		"empty specifier":    {[]string{"Bash()"}, "managed_settings.deny[0]"},
		"not a tool":         {[]string{"rm -rf /"}, "managed_settings.deny[0]"},
		"newline":            {[]string{"Bash(curl\n*)"}, "managed_settings.deny[0]"},
		"stated twice":       {[]string{"WebFetch", " WebFetch"}, "managed_settings.deny[1]"},
		"too long":           {[]string{"Bash(" + strings.Repeat("x", MaxManagedRuleBytes) + ")"}, "managed_settings.deny[0]"},
		"too many":           {tooMany, "managed_settings.deny"},
		"leading digit tool": {[]string{"1Bash"}, "managed_settings.deny[0]"},
		"space in tool name": {[]string{"Web Fetch"}, "managed_settings.deny[0]"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := ManagedSettingsPolicy{Deny: tc.deny}.Validate()
			if tc.field == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("Validate = %v, want a refusal of %s", err, tc.field)
			}
		})
	}
}

// longRules are n different rules of MaxManagedRuleBytes each, whose
// specifiers repeat fill.
func longRules(n int, fill string) []string {
	rules := make([]string, n)
	for i := range rules {
		head := fmt.Sprintf("Bash(%03d", i)
		pad := strings.Repeat(fill, MaxManagedRuleBytes)
		rules[i] = head + pad[:MaxManagedRuleBytes-len(head)-1] + ")"
	}
	return rules
}

// policyRendering is a valid deny list whose document is exactly size bytes.
func policyRendering(t *testing.T, size int) ManagedSettingsPolicy {
	t.Helper()
	rules := append(longRules(size/(MaxManagedRuleBytes+len(`"",`)), "x"), "Bash(last)")
	doc, err := RenderManagedSettings(ManagedSettingsPolicy{Deny: rules})
	if err != nil {
		t.Fatal(err)
	}
	pad := size - len(doc)
	if pad < 0 {
		t.Fatalf("the shortest list is already %d bytes, over %d", len(doc), size)
	}
	rules[len(rules)-1] = "Bash(last" + strings.Repeat("y", pad) + ")"
	policy := ManagedSettingsPolicy{Deny: rules}
	if doc, err = RenderManagedSettings(policy); err != nil || len(doc) != size {
		t.Fatalf("rendered %d bytes, %v; want %d", len(doc), err, size)
	}
	return policy
}

// assertTooLongToStart checks a refusal names the field, the size and the
// limit, and repeats no rule.
func assertTooLongToStart(t *testing.T, err error, policy ManagedSettingsPolicy) {
	t.Helper()
	doc, renderErr := RenderManagedSettings(policy)
	if renderErr != nil {
		t.Fatal(renderErr)
	}
	var invalid *InvalidInputError
	if !errors.As(err, &invalid) || invalid.Field != "managed_settings.deny" {
		t.Fatalf("a document of %d bytes: %v, want a refusal of managed_settings.deny", len(doc), err)
	}
	for _, want := range []string{strconv.Itoa(len(doc)), strconv.Itoa(MaxManagedSettingsBytes)} {
		if !strings.Contains(invalid.Message, want) {
			t.Errorf("the refusal %q does not say %s", invalid.Message, want)
		}
	}
	if strings.Contains(err.Error(), "Bash") {
		t.Error("the refusal repeats a rule")
	}
}

// TestManagedSettingsPolicy_ValidateBoundsTheRenderedDocument: rules each
// within their own bounds are refused together when their document is longer
// than a session can be started with, measured as it is rendered.
func TestManagedSettingsPolicy_ValidateBoundsTheRenderedDocument(t *testing.T) {
	t.Run("as many and as long as the rules may be", func(t *testing.T) {
		policy := ManagedSettingsPolicy{Deny: longRules(MaxManagedDenyRules, "x")}
		assertTooLongToStart(t, policy.Validate(), policy)
	})
	t.Run("exactly the limit", func(t *testing.T) {
		if err := policyRendering(t, MaxManagedSettingsBytes).Validate(); err != nil {
			t.Fatalf("a document of exactly the limit: %v", err)
		}
	})
	t.Run("one byte over", func(t *testing.T) {
		policy := policyRendering(t, MaxManagedSettingsBytes+1)
		assertTooLongToStart(t, policy.Validate(), policy)
	})
	t.Run("measured after escaping", func(t *testing.T) {
		const rules = 40
		if err := (ManagedSettingsPolicy{Deny: longRules(rules, "x")}).Validate(); err != nil {
			t.Fatalf("%d rules that need no escaping: %v", rules, err)
		}
		policy := ManagedSettingsPolicy{Deny: longRules(rules, "<&")}
		assertTooLongToStart(t, policy.Validate(), policy)
	})
	t.Run("at bind", func(t *testing.T) {
		b := testBinding()
		b.ManagedSettings = ManagedSettingsPolicy{Deny: longRules(MaxManagedDenyRules, "x")}
		assertTooLongToStart(t, b.Validate(), b.ManagedSettings)
	})
}

// TestProjectBinding_ValidateRefusesABadManagedSettingsPolicy: a project
// cannot be bound with a policy Claude Code would not read.
func TestProjectBinding_ValidateRefusesABadManagedSettingsPolicy(t *testing.T) {
	b := testBinding()
	b.ManagedSettings = ManagedSettingsPolicy{Deny: []string{"Bash(curl"}}
	var invalid *InvalidInputError
	if err := b.Validate(); !errors.As(err, &invalid) || invalid.Field != "managed_settings.deny[0]" {
		t.Fatalf("Validate = %v, want a refusal of managed_settings.deny[0]", err)
	}
	b.ManagedSettings = ManagedSettingsPolicy{Deny: testDeny}
	if err := b.Validate(); err != nil {
		t.Fatalf("Validate with a deny list: %v", err)
	}
}

// TestProjectBinding_ManagedSettingsRoundTrip: the policy is stored with the
// binding and a binding without one says nothing about it.
func TestProjectBinding_ManagedSettingsRoundTrip(t *testing.T) {
	b := testBinding()
	plain, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "managed_settings") {
		t.Fatalf("a binding with no policy writes one: %s", plain)
	}
	b.ManagedSettings = ManagedSettingsPolicy{Deny: testDeny}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var back ProjectBinding
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(back.ManagedSettings.Deny, testDeny) {
		t.Fatalf("deny = %v, want %v", back.ManagedSettings.Deny, testDeny)
	}
}

// TestRenderManagedSettings: no rule renders nothing; rules render the
// permissions block Claude Code reads, trimmed, in order, on one line.
func TestRenderManagedSettings(t *testing.T) {
	if doc, err := RenderManagedSettings(ManagedSettingsPolicy{}); err != nil || doc != nil {
		t.Fatalf("no policy rendered %s, %v", doc, err)
	}
	doc, err := RenderManagedSettings(ManagedSettingsPolicy{Deny: []string{" Read(./.env) ", "Bash(curl *)"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"permissions":{"deny":["Read(./.env)","Bash(curl *)"]}}`; string(doc) != want {
		t.Fatalf("doc = %s, want %s", doc, want)
	}
}

// assertSessionDenies checks a spawn carries the test deny list, and that
// the engine hands it to a Claude Code session as --settings.
func assertSessionDenies(t *testing.T, spawn *orchestration.SpawnSessionRequest) {
	t.Helper()
	var doc managedSettingsDocument
	if err := json.Unmarshal(spawn.ManagedSettings, &doc); err != nil {
		t.Fatalf("the session carries no managed settings: %q: %v", spawn.ManagedSettings, err)
	}
	if !slices.Equal(doc.Permissions.Deny, testDeny) {
		t.Fatalf("deny = %v, want %v", doc.Permissions.Deny, testDeny)
	}
	claude := *spawn
	claude.Backend = "claude"
	claude.ExtraArgs = slices.Clone(spawn.ExtraArgs)
	if err := orchestration.ApplyWorkerSpawnEnvironment(&claude, ""); err != nil {
		t.Fatalf("the engine refuses the settings: %v", err)
	}
	at := slices.Index(claude.ExtraArgs, "--settings")
	if at < 0 || claude.ExtraArgs[at+1] != string(spawn.ManagedSettings) {
		t.Fatalf("a Claude Code session is not handed the settings: %v", claude.ExtraArgs)
	}
}

// rebindManagedSettings stores the test tenant's binding again with the test
// deny list.
func rebindManagedSettings(t *testing.T, store *Store) {
	t.Helper()
	ctx := context.Background()
	b, err := store.GetBinding(ctx, testTenant, testBinding().ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	b.ManagedSettings = ManagedSettingsPolicy{Deny: testDeny}
	if _, err := store.PutBinding(ctx, testTenant, b); err != nil {
		t.Fatal(err)
	}
}

// TestRunner_TheWorkerSessionRunsUnderTheBindingsManagedSettings: a binding
// stating deny rules puts them on the worker's session; one stating none
// leaves the session as it was.
func TestRunner_TheWorkerSessionRunsUnderTheBindingsManagedSettings(t *testing.T) {
	rig := newRunnerRig(t)
	if err := rig.rebind(context.Background(), func(b *ProjectBinding) {
		b.Verification = []string{"true"}
		b.ManagedSettings = ManagedSettingsPolicy{Deny: testDeny}
	}); err != nil {
		t.Fatal(err)
	}
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")
	if err := rig.runner.Run(context.Background(), rig.job(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertSessionDenies(t, rig.agents.spawns[0])

	plain := newRunnerRig(t)
	plain.rebindVerification(t, "true")
	plain.workerWrote()
	plain.verdictOnPublish("APPROVED", "lgtm")
	if err := plain.runner.Run(context.Background(), plain.job(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := plain.agents.spawns[0].ManagedSettings; got != nil {
		t.Fatalf("a binding with no policy put settings on the worker: %s", got)
	}
}

// TestReviewRunner_TheReviewerSessionRunsUnderTheBindingsManagedSettings:
// the reviewer's session carries the same deny list.
func TestReviewRunner_TheReviewerSessionRunsUnderTheBindingsManagedSettings(t *testing.T) {
	rig := newReviewRunnerRig(t)
	rebindManagedSettings(t, rig.store)
	rig.reviewerSays(reviewSaying("fine", ReviewCodeApprove))
	rig.mustRun(41)
	assertSessionDenies(t, rig.agents.spawns[0])
}

// TestTriageRunner_TheTriageSessionRunsUnderTheBindingsManagedSettings:
// triage's session carries the same deny list.
func TestTriageRunner_TheTriageSessionRunsUnderTheBindingsManagedSettings(t *testing.T) {
	rig := newTriageRig(t)
	rebindManagedSettings(t, rig.store)
	rig.forge.putIssue(801, "an issue to triage")
	rig.answers("read it\n\nSDLC-TRIAGE: needs-info")
	if err := rig.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	rig.agents.mu.Lock()
	spawns := append([]*orchestration.SpawnSessionRequest(nil), rig.agents.spawns...)
	rig.agents.mu.Unlock()
	if len(spawns) != 1 {
		t.Fatalf("triage spawned %d sessions, want 1", len(spawns))
	}
	assertSessionDenies(t, spawns[0])
}
