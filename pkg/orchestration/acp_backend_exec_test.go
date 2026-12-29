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

package orchestration

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// codexRealStream is a VERBATIM capture from codex-cli 0.154.0 run as
// `codex exec --json --sandbox danger-full-access --skip-git-repo-check -`
// inside the Software Factory worker image (2026-09-13). The parser is written
// against this rather than against a guess at the schema, which is the whole
// reason the transport works.
const codexRealStream = `{"type":"thread.started","thread_id":"01a09c13-a057-7ad3-b4c7-274cbc93c4d0"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"OK"}}
{"type":"turn.completed","usage":{"input_tokens":15233,"cached_input_tokens":12160,"cache_write_input_tokens":0,"output_tokens":5,"reasoning_output_tokens":0}}`

func TestParseExecEvents_RealCodexStream(t *testing.T) {
	t.Parallel()
	turn, err := parseExecEvents(codexRealStream)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	if turn.text != "OK" {
		t.Errorf("text = %q, want %q", turn.text, "OK")
	}
	if turn.stopReason != "end_turn" {
		t.Errorf("stopReason = %q, want end_turn", turn.stopReason)
	}
	if turn.usage == nil {
		t.Fatal("usage = nil; the turn.completed event carried accounting and it must be attributed")
	}
	// codex's input_tokens INCLUDES cached_input_tokens (OpenAI accounting),
	// so the fresh prompt is 15233 − 12160. Carrying both whole counted every
	// cached token twice and priced a cache hit as a fresh prompt token.
	if turn.usage.InputTokens != 3073 || turn.usage.OutputTokens != 5 {
		t.Errorf("usage in/out = %d/%d, want 3073/5", turn.usage.InputTokens, turn.usage.OutputTokens)
	}
	if turn.usage.CacheReadInputTokens != 12160 {
		t.Errorf("CacheReadInputTokens = %d, want 12160", turn.usage.CacheReadInputTokens)
	}
	if turn.usage.Total() != 15238 {
		t.Errorf("Total = %d, want 15238 — the prompt codex metered plus its output, once", turn.usage.Total())
	}
}

// codexToolStream is a codex turn that reasons, runs a command that succeeds,
// edits a file and fails one MCP call, in that order (go-quicbaas#799).
const codexToolStream = `{"type":"thread.started","thread_id":"019a0000-0000-7000-8000-000000000001"}
{"type":"item.completed","item":{"id":"item_0","type":"reasoning","text":"look first"}}
{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"ls","aggregated_output":"a.go","exit_code":0,"status":"completed"}}
{"type":"item.completed","item":{"id":"item_2","type":"file_change","changes":[{"path":"a.go","kind":"update"}],"status":"completed"}}
{"type":"item.completed","item":{"id":"item_3","type":"mcp_tool_call","server":"s","tool":"search","status":"failed"}}
{"type":"item.completed","item":{"id":"item_4","type":"agent_message","text":"Done."}}
{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":2}}`

func TestParseExecEvents_KeepsTheTurnsToolItems(t *testing.T) {
	t.Parallel()
	turn, err := parseExecEvents(codexToolStream)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	want := []ContentBlock{
		{Type: ContentBlockThinking, Bytes: len("look first")},
		{Type: ContentBlockToolUse, ToolName: "command_execution", ToolUseID: "item_1"},
		{Type: ContentBlockToolResult, ToolUseID: "item_1"},
		{Type: ContentBlockToolUse, ToolName: "file_change", ToolUseID: "item_2"},
		{Type: ContentBlockToolResult, ToolUseID: "item_2"},
		{Type: ContentBlockToolUse, ToolName: "search", ToolUseID: "item_3"},
		{Type: ContentBlockToolResult, ToolUseID: "item_3", IsError: true},
		{Type: ContentBlockText, Text: "Done."},
	}
	got := turn.content()
	if len(got) != len(want) {
		t.Fatalf("content = %+v, want %d blocks", got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("block %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if census := turn.toolUse(); census == nil || census.Calls != 3 {
		t.Errorf("tool census = %+v, want 3 calls: one per tool item, none for reasoning or results", census)
	}
}

// TestExecTurn_ToolUseWithoutToolItemsIsAZeroCensus: a turn whose stream
// carried no tool item reports a measured zero, not a missing census.
func TestExecTurn_ToolUseWithoutToolItemsIsAZeroCensus(t *testing.T) {
	t.Parallel()
	turn, err := parseExecEvents(`{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"words"}}
{"type":"turn.completed"}`)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	if census := turn.toolUse(); census == nil || census.Calls != 0 {
		t.Fatalf("tool census = %+v, want a zero census", census)
	}
}

// TestExecTurn_AnUnreadableItemMakesTheCensusUnknown: an item codex completed
// but this parser could not decode may have been a tool call, so the turn's
// census is unknown (nil) rather than a count that could read as "no tools",
// whether or not other tool items decoded.
func TestExecTurn_AnUnreadableItemMakesTheCensusUnknown(t *testing.T) {
	t.Parallel()
	for name, stream := range map[string]string{
		"the only tool item is unreadable": `{"type":"item.completed","item":{"id":"item_1","type":"command_execution","status":7}}
{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"done"}}
{"type":"turn.completed"}`,
		"another tool item decoded": `{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"ls","status":"completed"}}
{"type":"item.completed","item":{"id":"item_2","type":"command_execution","status":7}}
{"type":"turn.completed"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			turn, err := parseExecEvents(stream)
			if err != nil {
				t.Fatalf("parseExecEvents: %v", err)
			}
			if census := turn.toolUse(); census != nil {
				t.Fatalf("tool census = %+v, want nil (unknown) when an item is unreadable", census)
			}
		})
	}
}

func TestParseExecEvents_AMalformedItemIsCountedAndTheAnswerKept(t *testing.T) {
	t.Parallel()
	turn, err := parseExecEvents(`{"type":"item.completed","item":{"id":"item_1","type":"command_execution","status":7}}
{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"kept"}}
{"type":"turn.completed"}`)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	got := turn.content()
	if len(got) != 2 || got[0].Type != ContentBlockUnreadable || got[0].Bytes == 0 {
		t.Fatalf("content = %+v, want an unreadable block that says how much was lost, then the text", got)
	}
	if got[1] != (ContentBlock{Type: ContentBlockText, Text: "kept"}) {
		t.Errorf("block 1 = %+v, want the answer", got[1])
	}
}

func TestCodexExecUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                         string
		input, cached, write, output int64
		wantFresh, wantRead          int64
		wantMalformed                bool
	}{
		{"cached part of input", 100, 60, 0, 7, 40, 60, false},
		{"nothing cached", 100, 0, 0, 7, 100, 0, false},
		{"cached exceeds input is repaired", 10, 60, 0, 7, 0, 60, true},
		// Round-2 review of #1063: a negative operand must be repaired BEFORE the
		// subtraction, never folded into it (100 - (-20) is not a 120 prompt).
		{"negative cached is repaired, not subtracted", 100, -20, 0, 7, 100, 0, true},
		{"negative input is repaired before the difference", -10, 5, 0, 7, 0, 5, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			usage := codexExecUsage(tc.input, tc.cached, tc.write, tc.output)
			if usage.InputTokens != tc.wantFresh || usage.CacheReadInputTokens != tc.wantRead || usage.OutputTokens != tc.output {
				t.Fatalf("usage = %+v, want fresh=%d read=%d out=%d", usage, tc.wantFresh, tc.wantRead, tc.output)
			}
			if usage.Malformed() != tc.wantMalformed {
				t.Fatalf("Malformed = %t, want %t", usage.Malformed(), tc.wantMalformed)
			}
		})
	}
}

func TestParseExecEvents_LastAgentMessageWins(t *testing.T) {
	t.Parallel()
	stream := `{"type":"turn.started"}
{"type":"item.completed","item":{"id":"i0","type":"agent_message","text":"first thought"}}
{"type":"item.completed","item":{"id":"i1","type":"reasoning","text":"ignored"}}
{"type":"item.completed","item":{"id":"i2","type":"agent_message","text":"final answer"}}
{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":2}}`
	turn, err := parseExecEvents(stream)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	if turn.text != "final answer" {
		t.Errorf("text = %q; a turn that revises itself is answered by its LAST agent message", turn.text)
	}
}

func TestParseExecEvents_ToleratesNoiseAndUnknownEvents(t *testing.T) {
	t.Parallel()
	// A banner, a bare warning line, an event type this build has never seen,
	// and a truncated JSON line. None of them is a parse failure: a CLI that
	// adds an event must not turn a working turn into an error.
	stream := `Codex CLI v0.154.0
warning: something cosmetic
{"type":"thread.started","thread_id":"t"}
{"type":"some.future.event","payload":{"a":1}}
{"type":"item.completed","item":{"id":"i0","type":"agent_message","text":"answer"}}
{"type":"turn.completed","usage":{"in
{"type":"turn.completed","usage":{"input_tokens":3,"output_tokens":4}}`
	turn, err := parseExecEvents(stream)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	if turn.text != "answer" {
		t.Errorf("text = %q, want answer", turn.text)
	}
	if turn.usage == nil || turn.usage.OutputTokens != 4 {
		t.Errorf("usage = %+v; the well-formed completion must still be read", turn.usage)
	}
}

func TestParseExecEvents_EmptyStreamIsNoTurn(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"", "\n", "not json at all\n"} {
		turn, err := parseExecEvents(in)
		if err != nil {
			t.Fatalf("parseExecEvents(%q): %v", in, err)
		}
		if turn.text != "" {
			t.Errorf("parseExecEvents(%q).text = %q, want empty", in, turn.text)
		}
	}
}

func TestParseExecEvents_TurnFailedIsAnErrorStopReason(t *testing.T) {
	t.Parallel()
	turn, err := parseExecEvents(`{"type":"turn.started"}
{"type":"turn.failed","error":"model refused"}`)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	if turn.stopReason != "error" {
		t.Errorf("stopReason = %q, want error", turn.stopReason)
	}
	if turn.text != "" {
		t.Errorf("text = %q, want empty for a failed turn", turn.text)
	}
}

func TestACPTransport_SelectorHonoursCLIMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cfg  ACPBackendConfig
		want ACPTransport
	}{
		{"zero value is jsonrpc", ACPBackendConfig{}, ACPTransportJSONRPC},
		{"CLIMode means stream-json", ACPBackendConfig{CLIMode: true}, ACPTransportStreamJSON},
		{"explicit exec", ACPBackendConfig{Transport: ACPTransportExec}, ACPTransportExec},
		{"explicit stream-json", ACPBackendConfig{Transport: ACPTransportStreamJSON}, ACPTransportStreamJSON},
		// A caller mid-migration that sets both gets the boolean's meaning,
		// which is the older and narrower statement.
		{"CLIMode wins over exec", ACPBackendConfig{CLIMode: true, Transport: ACPTransportExec}, ACPTransportStreamJSON},
		{"unknown transport falls back to jsonrpc", ACPBackendConfig{Transport: ACPTransport("wat")}, ACPTransportJSONRPC},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.cfg.transport(); got != tc.want {
				t.Errorf("transport() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExecTurnArgs_ShapeAndPromptStaysOffArgv(t *testing.T) {
	t.Parallel()
	cfg := ACPBackendConfig{
		ExecArgs:      []string{"exec", "--json", "--skip-git-repo-check"},
		ExecModelFlag: "--model",
		ExecStdinArg:  "-",
	}
	got := cfg.ExecTurnArgs("gpt-5.5", []string{"--extra"})
	want := []string{"exec", "--json", "--skip-git-repo-check", "--model", "gpt-5.5", "--extra", "-"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("argv = %v, want %v", got, want)
	}
	// No model and no flag must not leave a dangling argument.
	bare := ACPBackendConfig{ExecArgs: []string{"exec"}}.ExecTurnArgs("", nil)
	if strings.Join(bare, " ") != "exec" {
		t.Errorf("argv = %v, want just [exec]", bare)
	}
	// A model with no flag to carry it is dropped rather than passed bare,
	// which would land as a positional PROMPT on most CLIs.
	noFlag := ACPBackendConfig{ExecArgs: []string{"exec"}}.ExecTurnArgs("gpt-5.5", nil)
	if strings.Join(noFlag, " ") != "exec" {
		t.Errorf("argv = %v; a model with no ExecModelFlag must not become a positional argument", noFlag)
	}
}

func TestExecTurnInput_SystemPromptIsCarriedOnStdin(t *testing.T) {
	t.Parallel()
	// An exec CLI has no system-prompt flag, so it has to travel in the text.
	got := execTurnInput("BE TERSE", "session default", "do the thing")
	if !strings.Contains(got, "BE TERSE") {
		t.Error("the request's system prompt is missing")
	}
	if strings.Contains(got, "session default") {
		t.Error("the session default must not win over the request's own system prompt")
	}
	if !strings.HasSuffix(got, "do the thing") {
		t.Errorf("the prompt must come last, got %q", got)
	}
	// Falls back to the session's.
	if !strings.Contains(execTurnInput("", "session default", "p"), "session default") {
		t.Error("the session system prompt must be used when the request names none")
	}
	// Nothing to add means the prompt is passed through untouched, so a CLI
	// that is sensitive to leading content sees exactly what the caller sent.
	if execTurnInput("", "", "just this") != "just this" {
		t.Error("with no system prompt the input must be the prompt verbatim")
	}
}

func TestCredentialDirSpec_ConfiguredNeedsBothPaths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		spec CredentialDirSpec
		want bool
	}{
		{CredentialDirSpec{}, false},
		{CredentialDirSpec{Rel: ".codex"}, false},
		{CredentialDirSpec{Target: "/home/agent/.codex"}, false},
		{CredentialDirSpec{Rel: ".codex", Target: "/home/agent/.codex"}, true},
	}
	for _, tc := range cases {
		if got := tc.spec.configured(); got != tc.want {
			t.Errorf("configured(%+v) = %v, want %v", tc.spec, got, tc.want)
		}
	}
}

func TestCredentialDirSpec_ReadOnlyIsTheDefaultAndWritableIsOptIn(t *testing.T) {
	t.Parallel()
	// A credential the agent cannot alter is the default, and must stay so:
	// nothing should become writable by forgetting a field.
	if (CredentialDirSpec{Rel: ".config/opencode", Target: "/x"}).Writable {
		t.Error("Writable must default to false")
	}
	// codex refuses to start against a read-only CODEX_HOME, so its spec opts
	// in explicitly. See the field's doc comment for the measured error.
	codex := CredentialDirSpec{Rel: ".codex", Target: "/home/agent/.codex", HomeEnv: "CODEX_HOME", Writable: true}
	if !codex.configured() || !codex.Writable || codex.HomeEnv != "CODEX_HOME" {
		t.Errorf("codex spec = %+v; want configured, writable, CODEX_HOME", codex)
	}
}

// =============================================================================
// A later turn continues the first one's conversation (go-quicbaas#987)
// =============================================================================
//
// The container outlives an exec turn; the conversation did not. A reviewer
// reminded to state its verdict was reached by a fresh `codex exec` that had
// never seen the charter, the change or its own analysis. These pin that the
// second turn resumes the thread the first one reported.

// codexExecRig is a sandboxed exec-transport session over a recording
// container runtime that answers every turn with codexRealStream.
func codexExecRig(t *testing.T, cfg ACPBackendConfig) (*ACPBackend, *acpSession, *mockContainerRuntime) {
	t.Helper()
	runtime := &mockContainerRuntime{available: true, execResult: &container.ExecResult{Stdout: codexRealStream}}
	b := NewACPBackend(cfg)
	b.SetContainerRuntime(runtime)
	sess := &acpSession{
		id:           "sess-987",
		model:        "gpt-5.5",
		systemPrompt: "YOU ARE THE REVIEWER",
		extraArgs:    []string{"-c", `model_reasoning_effort="medium"`},
		containerID:  "container-987",
	}
	return b, sess, runtime
}

func codexExecConfig() ACPBackendConfig {
	return ACPBackendConfig{
		Command:        "codex",
		Transport:      ACPTransportExec,
		ExecArgs:       []string{"exec", "--json", "--skip-git-repo-check"},
		ExecModelFlag:  "--model",
		ExecStdinArg:   "-",
		ExecResumeArgs: []string{"resume"},
	}
}

func TestPromptExec_TheSecondTurnResumesTheFirstTurnsThread(t *testing.T) {
	t.Parallel()
	b, sess, runtime := codexExecRig(t, codexExecConfig())

	if _, err := b.promptExec(context.Background(), sess, &PromptRequest{Prompt: "review the change"}); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	if _, err := b.promptExec(context.Background(), sess, &PromptRequest{Prompt: "state your verdict"}); err != nil {
		t.Fatalf("second turn: %v", err)
	}

	runtime.mu.Lock()
	calls := append([]mockExecCall(nil), runtime.execCalls...)
	runtime.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("exec calls = %d, want 2", len(calls))
	}
	first := strings.Join(calls[0].Spec.Cmd, " ")
	if strings.Contains(first, "resume") {
		t.Fatalf("the first turn has no thread to resume: %s", first)
	}
	want := `codex exec --json --skip-git-repo-check -c model_reasoning_effort="medium" resume --model gpt-5.5 01a09c13-a057-7ad3-b4c7-274cbc93c4d0 -`
	if got := strings.Join(calls[1].Spec.Cmd, " "); got != want {
		t.Fatalf("second turn argv = %s\nwant %s", got, want)
	}
	// The conversation already holds the system prompt; the resumed turn
	// carries the new prompt and nothing restated.
	if got := string(calls[1].Spec.Stdin); got != "state your verdict" {
		t.Fatalf("second turn stdin = %q, want the prompt alone", got)
	}
	if !strings.Contains(string(calls[0].Spec.Stdin), "YOU ARE THE REVIEWER") {
		t.Fatal("the first turn must carry the session's system prompt")
	}
	// Both turns ran in the session's own container.
	for i, call := range calls {
		if call.ContainerID != "container-987" {
			t.Fatalf("turn %d ran in %q, want the session's container", i+1, call.ContainerID)
		}
	}
}

func TestPromptExec_ACLIWithNoResumeStartsEveryTurnFresh(t *testing.T) {
	t.Parallel()
	cfg := codexExecConfig()
	cfg.ExecResumeArgs = nil
	b, sess, runtime := codexExecRig(t, cfg)
	for i := 0; i < 2; i++ {
		if _, err := b.promptExec(context.Background(), sess, &PromptRequest{Prompt: "p"}); err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	for i, call := range runtime.execCalls {
		if strings.Contains(strings.Join(call.Spec.Cmd, " "), "resume") {
			t.Fatalf("turn %d resumed with no ExecResumeArgs configured: %v", i+1, call.Spec.Cmd)
		}
	}
}

func TestParseExecEvents_ReportsTheThreadAndRefusesOneThatIsNotAnIdentifier(t *testing.T) {
	t.Parallel()
	turn, err := parseExecEvents(codexRealStream)
	if err != nil {
		t.Fatalf("parseExecEvents: %v", err)
	}
	if turn.threadID != "01a09c13-a057-7ad3-b4c7-274cbc93c4d0" {
		t.Fatalf("threadID = %q, want the thread.started id", turn.threadID)
	}
	// The id goes back on argv, so anything that could be read as a flag or
	// is not a plain identifier is dropped rather than resumed.
	for _, bad := range []string{"--last", "a b", "x;rm", ""} {
		stream := `{"type":"thread.started","thread_id":` + strconv.Quote(bad) + `}
{"type":"item.completed","item":{"id":"i0","type":"agent_message","text":"OK"}}`
		turn, err := parseExecEvents(stream)
		if err != nil {
			t.Fatalf("parseExecEvents(%q): %v", bad, err)
		}
		if turn.threadID != "" {
			t.Fatalf("thread id %q was accepted", bad)
		}
	}
}
