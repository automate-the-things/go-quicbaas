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

package grpc

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// turnBackend is a node's backend that runs a turn with turn.
type turnBackend struct {
	toolBackend
	turn func(req *orchestration.PromptRequest) string
}

func (b turnBackend) Prompt(_ context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	answer := b.turn(req)
	return &orchestration.PromptResponse{SessionID: req.SessionID,
		Content: []orchestration.ContentBlock{{Type: "text", Text: answer}}}, nil
}

func emitTool(req *orchestration.PromptRequest, invocation string) {
	req.EventCallback(&orchestration.SessionEvent{
		SessionID: req.SessionID, Kind: orchestration.KindToolInvocation,
		ToolInvocation: &orchestration.ToolInvocationPayload{Name: "Read", InvocationID: invocation}})
}

// attachedTools returns the tool invocations attach delivers, in order.
func attachedTools(ctx context.Context, t *testing.T, server *OrchestratorServer) []string {
	t.Helper()
	var tools []string
	for _, event := range attachedEvents(ctx, t, server) {
		if event.ToolInvocation != nil {
			tools = append(tools, event.ToolInvocation.InvocationID)
		}
	}
	return tools
}

// TestAttach_ShowsTheToolEventsOfOverlappingPrompts: a second prompt is
// admitted while the first turn runs, so its own events take the numbers that
// follow the head the node was given, and the second turn starts while the
// first one's tool event is still on the node. Attach shows both.
func TestAttach_ShowsTheToolEventsOfOverlappingPrompts(t *testing.T) {
	ctx := orchestration.ContextWithTenant(tenantctx.WithTenant(context.Background(), restartedTenant), restartedTenant)
	running, admitted, eventsOpen := make(chan struct{}), make(chan struct{}), make(chan struct{})
	backend := turnBackend{turn: func(req *orchestration.PromptRequest) string {
		if req.Prompt == "first" {
			close(running)
			<-admitted
		}
		emitTool(req, req.Prompt)
		if req.Prompt == "second" {
			close(eventsOpen)
		}
		return "done"
	}}
	control, server := startRestartedNode(ctx, t, backend, eventsOpen)

	_, err := control.PromptSessionAsync(ctx, &orchestration.PromptSessionRequest{SessionID: restartedSession, Prompt: "first"})
	require.NoError(t, err)
	<-running
	_, err = control.PromptSessionAsync(ctx, &orchestration.PromptSessionRequest{SessionID: restartedSession, Prompt: "second"})
	close(admitted)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return len(attachedTools(ctx, t, server)) >= 2 }, 15*time.Second, 20*time.Millisecond,
		"attach does not show the tool event of each turn")
	assert.Equal(t, []string{"first", "second"}, attachedTools(ctx, t, server))
}

// lostAckStream fails the acknowledgment of the first event after the event
// is stored. It reads the node's next event before that and drops it, as a
// connection does that breaks with a message on its way.
type lostAckStream struct {
	grpc.ServerStream
	once *sync.Once
}

func (s lostAckStream) SendMsg(message any) error {
	var lost error
	s.once.Do(func() {
		if err := s.RecvMsg(&pb.PushEventRequest{}); err != nil {
			lost = err
			return
		}
		lost = status.Error(codes.Unavailable, "the connection is lost")
	})
	if lost != nil {
		return lost
	}
	return s.ServerStream.SendMsg(message)
}

// TestAttach_ShowsAnEventOnceWhenItsAcknowledgmentIsLost: the node sends the
// events it has no acknowledgment for again. The one that was stored is not
// stored twice, and the one behind it is not lost.
func TestAttach_ShowsAnEventOnceWhenItsAcknowledgmentIsLost(t *testing.T) {
	ctx := orchestration.ContextWithTenant(tenantctx.WithTenant(context.Background(), restartedTenant), restartedTenant)
	var streams atomic.Int32
	var once sync.Once
	loseFirst := grpc.StreamInterceptor(func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		streams.Add(1)
		return handler(srv, lostAckStream{ServerStream: stream, once: &once})
	})
	backend := turnBackend{turn: func(req *orchestration.PromptRequest) string {
		emitTool(req, "one")
		emitTool(req, "two")
		return "done"
	}}
	control, server := startRestartedNode(ctx, t, backend, nil, loseFirst)

	_, err := control.PromptSession(ctx, &orchestration.PromptSessionRequest{SessionID: restartedSession, Prompt: "first"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(attachedTools(ctx, t, server)) >= 2 }, 10*time.Second, 20*time.Millisecond,
		"attach does not show both tool events")
	assert.Equal(t, []string{"one", "two"}, attachedTools(ctx, t, server))
	assert.EqualValues(t, 2, streams.Load(), "the node did not send the events again on a second stream")
}

// TestAttach_ShowsTheAnswerOfANodeOnce: the answer's text is in the log once,
// whether the node's events carried it or only its response does.
func TestAttach_ShowsTheAnswerOfANodeOnce(t *testing.T) {
	for name, forwarded := range map[string]bool{"forwarded and returned": true, "only returned": false} {
		t.Run(name, func(t *testing.T) {
			ctx := orchestration.ContextWithTenant(tenantctx.WithTenant(context.Background(), restartedTenant), restartedTenant)
			backend := turnBackend{turn: func(req *orchestration.PromptRequest) string {
				if forwarded {
					req.EventCallback(&orchestration.SessionEvent{
						SessionID: req.SessionID, Kind: orchestration.KindAssistantChunk,
						AssistantChunk: &orchestration.AssistantChunkPayload{Text: "the answer"}})
				}
				return "the answer"
			}}
			control, server := startRestartedNode(ctx, t, backend, nil)

			response, err := control.PromptSession(ctx, &orchestration.PromptSessionRequest{SessionID: restartedSession, Prompt: "first"})
			require.NoError(t, err)
			require.Len(t, response.Content, 1)
			assert.Equal(t, "the answer", response.Content[0].Text)

			var texts []string
			for _, event := range attachedEvents(ctx, t, server) {
				if event.AssistantChunk != nil {
					texts = append(texts, event.AssistantChunk.Text)
				}
			}
			assert.Equal(t, []string{"the answer"}, texts)
		})
	}
}
