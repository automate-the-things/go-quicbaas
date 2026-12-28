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

package orchestrator

import (
	"encoding/json"
	"testing"
)

func TestSessionEventEnvelope_Event(t *testing.T) {
	t.Run("assistant chunk", func(t *testing.T) {
		env := &SessionEventEnvelope{PayloadJSON: []byte(`{"sequence":7,"session_id":"s1","tenant_id":"t1","kind":"assistant_chunk",` +
			`"assistant_chunk":{"text":"hello","stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":5,` +
			`"cache_creation_input_tokens":2,"cache_read_input_tokens":1}}}`)}
		evt, err := env.Event()
		if err != nil {
			t.Fatalf("Event: %v", err)
		}
		if evt.Sequence != 7 || evt.SessionID != "s1" || evt.TenantID != "t1" || evt.Kind != KindAssistantChunk {
			t.Fatalf("header = %+v", evt)
		}
		c := evt.AssistantChunk
		if c == nil {
			t.Fatal("AssistantChunk is nil")
		}
		if c.Text != "hello" {
			t.Errorf("Text = %q", c.Text)
		}
		if c.StopReason != "end_turn" {
			t.Errorf("StopReason = %q", c.StopReason)
		}
		if c.Usage == nil {
			t.Fatal("Usage is nil")
		}
		want := TokenUsage{InputTokens: 3, OutputTokens: 5, CacheCreationInputTokens: 2, CacheReadInputTokens: 1}
		if *c.Usage != want {
			t.Errorf("Usage = %+v, want %+v", *c.Usage, want)
		}
	})

	t.Run("tool invocation", func(t *testing.T) {
		env := &SessionEventEnvelope{PayloadJSON: []byte(`{"sequence":2,"kind":"tool_invocation",` +
			`"tool_invocation":{"invocation_id":"inv-1","name":"Bash","args":{"command":"ls -la","n":[1,2]}}}`)}
		evt, err := env.Event()
		if err != nil {
			t.Fatalf("Event: %v", err)
		}
		ti := evt.ToolInvocation
		if ti == nil {
			t.Fatal("ToolInvocation is nil")
		}
		if ti.InvocationID != "inv-1" || ti.Name != "Bash" {
			t.Errorf("ToolInvocation = %+v", ti)
		}
		if got, want := string(ti.Args), `{"command":"ls -la","n":[1,2]}`; got != want {
			t.Errorf("Args = %s, want %s", got, want)
		}
	})

	t.Run("session process gone", func(t *testing.T) {
		env := &SessionEventEnvelope{PayloadJSON: []byte(`{"session_id":"s1","tenant_id":"t1","kind":"session_process_gone",` +
			`"node_restart":{"run_id":"run-1"}}`)}
		evt, err := env.Event()
		if err != nil {
			t.Fatalf("Event: %v", err)
		}
		if evt.Kind != KindSessionProcessGone {
			t.Errorf("Kind = %q", evt.Kind)
		}
		if evt.NodeRestart == nil {
			t.Fatal("NodeRestart is nil")
		}
		if evt.NodeRestart.RunID != "run-1" {
			t.Errorf("RunID = %q", evt.NodeRestart.RunID)
		}
	})

	t.Run("unknown kind", func(t *testing.T) {
		env := &SessionEventEnvelope{PayloadJSON: []byte(`{"sequence":3,"kind":"from_the_future"}`)}
		evt, err := env.Event()
		if err != nil {
			t.Fatalf("Event: %v", err)
		}
		if evt.Kind != SessionEventKind("from_the_future") {
			t.Errorf("Kind = %q", evt.Kind)
		}
	})
}

func TestSessionEventEnvelope_EventRefusesBadInput(t *testing.T) {
	cases := []struct {
		name string
		env  *SessionEventEnvelope
	}{
		{"nil envelope", nil},
		{"empty payload", &SessionEventEnvelope{}},
		{"not JSON", &SessionEventEnvelope{PayloadJSON: []byte("not json")}},
		{"wrong-typed field", &SessionEventEnvelope{PayloadJSON: []byte(`{"sequence":"x"}`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evt, err := tc.env.Event()
			if err == nil {
				t.Fatalf("Event() = %+v, want an error", evt)
			}
			if evt != nil {
				t.Errorf("Event() returned an event with the error: %+v", evt)
			}
		})
	}
}

// TestSessionEvent_EventID holds the event ID the server sends: it reaches the
// client, and an event without one is written without the key.
func TestSessionEvent_EventID(t *testing.T) {
	t.Run("decodes", func(t *testing.T) {
		env := &SessionEventEnvelope{PayloadJSON: []byte(`{"sequence":4,"event_id":"evt-1","session_id":"s1",` +
			`"kind":"system_message"}`)}
		evt, err := env.Event()
		if err != nil {
			t.Fatalf("Event: %v", err)
		}
		if evt.EventID != "evt-1" {
			t.Errorf("EventID = %q, want %q", evt.EventID, "evt-1")
		}
	})

	encodes := []struct {
		name    string
		eventID string
		wantKey bool
	}{
		{"encodes with the key when set", "evt-1", true},
		{"encodes without the key when empty", "", false},
	}
	for _, tc := range encodes {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(SessionEvent{Sequence: 4, EventID: tc.eventID, SessionID: "s1", Kind: KindSystemMessage})
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(raw, &keys); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			got, ok := keys["event_id"]
			if ok != tc.wantKey {
				t.Fatalf("event_id present = %t, want %t in %s", ok, tc.wantKey, raw)
			}
			if tc.wantKey && string(got) != `"evt-1"` {
				t.Errorf("event_id = %s", got)
			}
		})
	}
}
