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
	"fmt"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// SessionEventKind discriminates the payload carried by a SessionEvent.
type SessionEventKind string

const (
	// KindPromptSubmitted records a prompt sent to the agent.
	KindPromptSubmitted SessionEventKind = "prompt_submitted"

	// KindAssistantChunk records one fragment of assistant output.
	KindAssistantChunk SessionEventKind = "assistant_chunk"

	// KindAgentThought records a fragment of the agent's reasoning.
	KindAgentThought SessionEventKind = "agent_thought"

	// KindToolInvocation records the agent invoking a tool.
	KindToolInvocation SessionEventKind = "tool_invocation"

	// KindToolResult records the result of a prior tool invocation.
	KindToolResult SessionEventKind = "tool_result"

	// KindFileOp records a file operation produced by a tool.
	KindFileOp SessionEventKind = "file_op"

	// KindSystemMessage records an orchestrator-internal event.
	KindSystemMessage SessionEventKind = "system_message"

	// KindOperatorJoined records an operator attaching to the session.
	KindOperatorJoined SessionEventKind = "operator_joined"

	// KindOperatorLeft records an operator detaching from the session.
	KindOperatorLeft SessionEventKind = "operator_left"

	// KindSessionClosed records session termination.
	KindSessionClosed SessionEventKind = "session_closed"

	// KindSessionProcessGone is a node's report that a restart took a session's
	// process. It is never part of a session's event log.
	KindSessionProcessGone SessionEventKind = "session_process_gone"

	// KindSessionResumed records a session reattach after a restart.
	KindSessionResumed SessionEventKind = "session_resumed"

	// KindAccountRotated records the session moving to another pooled account.
	KindAccountRotated SessionEventKind = "account_rotated"

	// KindInferenceSubmitted records a stateless inference prompt.
	KindInferenceSubmitted SessionEventKind = "inference_submitted"

	// KindInferenceCompleted records the completion of a stateless inference.
	KindInferenceCompleted SessionEventKind = "inference_completed"

	// KindTurnStarted marks the orchestrator accepting an agent turn.
	KindTurnStarted SessionEventKind = "turn_started"

	// KindTurnCompleted marks an accepted turn finishing successfully.
	KindTurnCompleted SessionEventKind = "turn_completed"

	// KindTurnFailed marks an accepted turn ending in an error.
	KindTurnFailed SessionEventKind = "turn_failed"
)

// TokenUsage is a turn's token accounting as the backend reported it.
type TokenUsage struct {
	// InputTokens is the number of uncached prompt tokens consumed.
	InputTokens int64 `json:"input_tokens,omitempty"`

	// OutputTokens is the number of tokens the agent generated.
	OutputTokens int64 `json:"output_tokens,omitempty"`

	// CacheCreationInputTokens is the number of prompt tokens written to the cache.
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens,omitempty"`

	// CacheReadInputTokens is the number of prompt tokens served from the cache.
	CacheReadInputTokens int64 `json:"cache_read_input_tokens,omitempty"`
}

// TurnStartedPayload is the payload for KindTurnStarted.
type TurnStartedPayload struct {
	// TurnID correlates this event with the event that closes the turn.
	TurnID string `json:"turn_id"`

	// Backend is the agent backend the turn was dispatched to.
	Backend string `json:"backend,omitempty"`

	// Model is the model resolved for the turn, when known up front.
	Model string `json:"model,omitempty"`
}

// TurnCompletedPayload is the payload for KindTurnCompleted.
type TurnCompletedPayload struct {
	// TurnID matches the TurnStartedPayload that opened the turn.
	TurnID string `json:"turn_id"`

	// StopReason is why the agent stopped.
	StopReason string `json:"stop_reason,omitempty"`

	// Model is the model that produced the turn.
	Model string `json:"model,omitempty"`

	// DurationMS is the wall-clock time the turn took, in milliseconds.
	DurationMS int64 `json:"duration_ms,omitempty"`

	// Usage is the turn's token accounting, or nil when none was reported.
	Usage *TokenUsage `json:"usage,omitempty"`
}

// TurnFailedPayload is the payload for KindTurnFailed.
type TurnFailedPayload struct {
	// TurnID matches the TurnStartedPayload that opened the turn.
	TurnID string `json:"turn_id"`

	// Error is the failure text surfaced to operators.
	Error string `json:"error"`

	// DurationMS is the wall-clock time before the failure, in milliseconds.
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// SessionEvent mirrors the event the server stores in the session event log, so that a client needs no server package to read it.
type SessionEvent struct {
	// Sequence is the per-session event counter, starting at 1.
	Sequence uint64 `json:"sequence"`

	// EventID is the producer's own name for the event, set when the producer
	// may send the same event again. A session's log holds one event per ID, so
	// a client can use it to recognise an event it has already seen. It is empty
	// for most events; order and resume by Sequence, which every stored event has.
	EventID string `json:"event_id,omitempty"`

	// SessionID is the session this event belongs to.
	SessionID string `json:"session_id"`

	// TenantID is the tenant namespace.
	TenantID string `json:"tenant_id"`

	// Timestamp is when the event was produced, in UTC.
	Timestamp time.Time `json:"timestamp"`

	// Source identifies the producer.
	Source string `json:"source,omitempty"`

	// Kind selects the payload.
	Kind SessionEventKind `json:"kind"`

	// Prompt is the payload of KindPromptSubmitted.
	Prompt *PromptSubmittedPayload `json:"prompt,omitempty"`
	// AssistantChunk is the payload of KindAssistantChunk.
	AssistantChunk *AssistantChunkPayload `json:"assistant_chunk,omitempty"`
	// Thought is the payload of KindAgentThought.
	Thought *AgentThoughtPayload `json:"thought,omitempty"`
	// ToolInvocation is the payload of KindToolInvocation.
	ToolInvocation *ToolInvocationPayload `json:"tool_invocation,omitempty"`
	// ToolResult is the payload of KindToolResult.
	ToolResult *ToolResultPayload `json:"tool_result,omitempty"`
	// FileOp is the payload of KindFileOp.
	FileOp *FileOpPayload `json:"file_op,omitempty"`
	// System is the payload of KindSystemMessage.
	System *SystemMessagePayload `json:"system,omitempty"`
	// OperatorJoined is the payload of KindOperatorJoined.
	OperatorJoined *OperatorJoinedPayload `json:"operator_joined,omitempty"`
	// OperatorLeft is the payload of KindOperatorLeft.
	OperatorLeft *OperatorLeftPayload `json:"operator_left,omitempty"`
	// Closed is the payload of KindSessionClosed.
	Closed *SessionClosedPayload `json:"closed,omitempty"`
	// Resumed is the payload of KindSessionResumed.
	Resumed *SessionResumedPayload `json:"resumed,omitempty"`
	// TurnStarted is the payload of KindTurnStarted.
	TurnStarted *TurnStartedPayload `json:"turn_started,omitempty"`
	// TurnCompleted is the payload of KindTurnCompleted.
	TurnCompleted *TurnCompletedPayload `json:"turn_completed,omitempty"`
	// TurnFailed is the payload of KindTurnFailed.
	TurnFailed *TurnFailedPayload `json:"turn_failed,omitempty"`
	// NodeRestart is the payload of KindSessionProcessGone.
	NodeRestart *NodeRestartPayload `json:"node_restart,omitempty"`
}

// PromptSubmittedPayload is the payload for KindPromptSubmitted.
type PromptSubmittedPayload struct {
	// Prompt is the submitted text.
	Prompt string `json:"prompt"`

	// Model is the requested model, or empty for the session default.
	Model string `json:"model,omitempty"`

	// SystemPrompt is an optional system message applied to this prompt.
	SystemPrompt string `json:"system_prompt,omitempty"`

	// TruncatedBytes is non-zero when the stored text was clipped.
	TruncatedBytes int64 `json:"truncated_bytes,omitempty"`
}

// AssistantChunkPayload carries one fragment of assistant output.
type AssistantChunkPayload struct {
	// Text is the assistant output for this chunk.
	Text string `json:"text"`

	// StopReason is non-empty only on the terminal chunk of a response.
	StopReason string `json:"stop_reason,omitempty"`

	// Model is the model that produced this chunk.
	Model string `json:"model,omitempty"`

	// Usage is the turn's token accounting, set on a non-streaming turn's chunk.
	Usage *TokenUsage `json:"usage,omitempty"`

	// TruncatedBytes is non-zero when Text was clipped.
	TruncatedBytes int64 `json:"truncated_bytes,omitempty"`
}

// AgentThoughtPayload carries one fragment of agent reasoning.
type AgentThoughtPayload struct {
	// Text is the reasoning text for this fragment.
	Text string `json:"text"`

	// TruncatedBytes is non-zero when Text was clipped.
	TruncatedBytes int64 `json:"truncated_bytes,omitempty"`
}

// ToolInvocationPayload describes a tool call the agent made.
type ToolInvocationPayload struct {
	// InvocationID identifies this invocation for its result.
	InvocationID string `json:"invocation_id"`

	// Name is the tool name.
	Name string `json:"name"`

	// Args is the tool's input as JSON.
	Args json.RawMessage `json:"args,omitempty"`

	// TruncatedBytes is non-zero when Args was replaced for size.
	TruncatedBytes int64 `json:"truncated_bytes,omitempty"`
}

// ToolResultPayload carries the result of a prior ToolInvocation.
type ToolResultPayload struct {
	// InvocationID links back to the invocation.
	InvocationID string `json:"invocation_id"`

	// Content is the tool's output.
	Content string `json:"content,omitempty"`

	// IsError indicates the tool returned an error.
	IsError bool `json:"is_error,omitempty"`

	// TruncatedBytes is non-zero when Content was clipped.
	TruncatedBytes int64 `json:"truncated_bytes,omitempty"`
}

// FileOpPayload records a file operation produced by a tool.
type FileOpPayload struct {
	// Op is "read", "write", "edit", or "delete".
	Op string `json:"op"`

	// Path is the workspace path.
	Path string `json:"path"`

	// Size is the resulting file size in bytes, when known.
	Size int64 `json:"size,omitempty"`

	// Diff is a unified-diff snippet for edit operations.
	Diff string `json:"diff,omitempty"`

	// InvocationID ties this operation to its tool invocation.
	InvocationID string `json:"invocation_id,omitempty"`
}

// SystemMessagePayload carries an orchestrator-level message.
type SystemMessagePayload struct {
	// Level is "info", "warn", or "error".
	Level string `json:"level"`

	// Message is the human-readable message.
	Message string `json:"message"`

	// Code is an optional machine-readable tag.
	Code string `json:"code,omitempty"`
}

// OperatorJoinedPayload records an operator attaching to a session.
type OperatorJoinedPayload struct {
	// OperatorID is the user ID of the attaching operator.
	OperatorID string `json:"operator_id"`

	// DisplayName is the operator's friendly name if available.
	DisplayName string `json:"display_name,omitempty"`

	// Interface is "cli", "web", "signal", or "sdk".
	Interface string `json:"interface"`
}

// OperatorLeftPayload records an operator detaching from a session.
type OperatorLeftPayload struct {
	// OperatorID is the user ID of the detaching operator.
	OperatorID string `json:"operator_id"`
	// DisplayName is the operator's friendly name if available.
	DisplayName string `json:"display_name,omitempty"`
	// Interface is "cli", "web", "signal", or "sdk".
	Interface string `json:"interface"`
}

// SessionClosedPayload is the final event on a session log.
type SessionClosedPayload struct {
	// Reason is why the session ended.
	Reason string `json:"reason"`

	// Detail is optional free-form context.
	Detail string `json:"detail,omitempty"`
}

// SessionResumedPayload records a session reattach after a restart.
type SessionResumedPayload struct {
	// ResumedBy identifies what triggered the resume.
	ResumedBy string `json:"resumed_by"`
}

// NodeRestartPayload is the payload for KindSessionProcessGone.
type NodeRestartPayload struct {
	// RunID names the daemon run that made the report.
	RunID string `json:"run_id"`
}

// Event decodes the envelope's payload into a SessionEvent. An unknown kind is
// not an error: the event keeps its Kind and carries no payload.
func (e *SessionEventEnvelope) Event() (*SessionEvent, error) {
	if e == nil {
		return nil, errors.NewInvalidInput("orchestrator.SessionEventEnvelope.Event", "envelope is required")
	}
	var evt SessionEvent
	if err := json.Unmarshal(e.PayloadJSON, &evt); err != nil {
		return nil, fmt.Errorf("decode session event: %w", err)
	}
	return &evt, nil
}
