// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// OrchestratorSDK is the subset of the QuicBaaS orchestrator client the
// bot uses. Declared as an interface so tests can substitute a mock.
type OrchestratorSDK interface {
	SpawnSession(ctx context.Context, req *orchestratorSDK.SpawnSessionRequest) (*orchestratorSDK.SpawnSessionResponse, error)
	PromptSession(ctx context.Context, req *orchestratorSDK.PromptSessionRequest) (*orchestratorSDK.PromptSessionResponse, error)
	CloseSession(ctx context.Context, req *orchestratorSDK.CloseSessionRequest) (*orchestratorSDK.CloseSessionResponse, error)
	ListSessions(ctx context.Context, req *orchestratorSDK.ListSessionsRequest) (*orchestratorSDK.ListSessionsResponse, error)
	ListFleetNodes(ctx context.Context, req *orchestratorSDK.ListFleetNodesRequest) (*orchestratorSDK.ListFleetNodesResponse, error)
	SessionStatus(ctx context.Context, req *orchestratorSDK.SessionStatusRequest) (*orchestratorSDK.SessionStatusResponse, error)
	StartJob(ctx context.Context, req *orchestratorSDK.StartJobRequest) (*orchestratorSDK.StartJobResponse, error)
	SubscribeSessionEvents(ctx context.Context, req *orchestratorSDK.SubscribeSessionEventsRequest) (<-chan *orchestratorSDK.SessionEventEnvelope, error)
}

// SignalIO is the subset of SignalClient the bot drives. Declared as
// an interface so tests can inject a FakeSignalIO.
type SignalIO interface {
	Sender
	Incoming() <-chan InboundMessage
}

// BotConfigRuntime carries the assembled runtime dependencies that the
// CLI build layer (`cmd/quicbaas/signalbridge.go`) injects.
type BotConfigRuntime struct {
	Config       *BotConfig
	Signal       SignalIO
	Orchestrator OrchestratorSDK
	Auth         AuthBridge
	Manager      *SessionManager
	Translator   *EventTranslator
	Parser       *IntentParser
	Logger       interfaces.Logger
}

// OrchestratorBot is the top-level runtime. Run blocks until Stop is
// called or the context is cancelled. All goroutines are tracked and
// drained on Stop so there are no leaks at shutdown.
type OrchestratorBot struct {
	cfg          *BotConfig
	signal       SignalIO
	orchestrator OrchestratorSDK
	auth         AuthBridge
	manager      *SessionManager
	translator   *EventTranslator
	parser       *IntentParser
	logger       interfaces.Logger

	cancelMu sync.Mutex
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	// subscriptions holds the latest event forwarder of each conversation,
	// by conversation ID, so detach + session closure can cancel only that
	// branch without tearing down the whole bot. A cancelled one stays until
	// it is replaced: its successor waits for it to end.
	subsMu        sync.Mutex
	subscriptions map[string]*eventSubscription

	running atomic.Bool

	// onRunning, when set, is called by Run as soon as the bot counts as
	// running and before its cancel func is stored. Tests use it to land
	// a Stop in that window.
	onRunning func()
}

// eventSubscription is one goroutine that forwards the events of a session
// to a conversation. OrchestratorBot.subsMu guards stopped.
type eventSubscription struct {
	sessionID string
	cancel    context.CancelFunc
	stopped   bool
	done      chan struct{} // closed when the goroutine has ended
}

// forwards reports whether s still forwards the events of sessionID.
func (s *eventSubscription) forwards(sessionID string) bool {
	if s.stopped || s.sessionID != sessionID {
		return false
	}
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// NewOrchestratorBot validates the runtime and returns a bot ready to
// Run.
func NewOrchestratorBot(rt BotConfigRuntime) (*OrchestratorBot, error) {
	const op = "signalbridge.NewOrchestratorBot"
	if rt.Config == nil {
		return nil, newError(op, ErrKindInvalidInput, "Config is required")
	}
	if rt.Signal == nil {
		return nil, newError(op, ErrKindInvalidInput, "Signal is required")
	}
	if rt.Orchestrator == nil {
		return nil, newError(op, ErrKindInvalidInput, "Orchestrator is required")
	}
	if rt.Auth == nil {
		return nil, newError(op, ErrKindInvalidInput, "Auth is required")
	}
	if rt.Manager == nil {
		return nil, newError(op, ErrKindInvalidInput, "Manager is required")
	}
	if rt.Translator == nil {
		return nil, newError(op, ErrKindInvalidInput, "Translator is required")
	}
	if rt.Parser == nil {
		rt.Parser = NewIntentParser()
	}
	if rt.Logger == nil {
		return nil, newError(op, ErrKindInvalidInput, "Logger is required")
	}
	return &OrchestratorBot{
		cfg:           rt.Config,
		signal:        rt.Signal,
		orchestrator:  rt.Orchestrator,
		auth:          rt.Auth,
		manager:       rt.Manager,
		translator:    rt.Translator,
		parser:        rt.Parser,
		logger:        rt.Logger,
		subscriptions: make(map[string]*eventSubscription),
	}, nil
}

// Run blocks until Stop is called or ctx is cancelled.
func (b *OrchestratorBot) Run(ctx context.Context) error {
	const op = "signalbridge.OrchestratorBot.Run"
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// The bot counts as running and its cancel func is stored under one
	// lock, so a Stop never sees a running bot without a cancel func.
	b.cancelMu.Lock()
	if !b.running.CompareAndSwap(false, true) {
		b.cancelMu.Unlock()
		return newError(op, ErrKindConflict, "bot already running")
	}
	if b.onRunning != nil {
		b.onRunning()
	}
	b.cancel = cancel
	b.cancelMu.Unlock()
	defer b.running.Store(false)

	// Resume subscriptions for any session persisted as attached.
	for _, sid := range b.manager.AttachedSessions() {
		for _, conv := range b.manager.ConversationsForSession(sid) {
			b.startEventSubscription(runCtx, conv.ConversationID, conv.Kind, sid)
		}
	}

	b.wg.Add(1)
	go b.inboundLoop(runCtx)

	// Block on the run context. The inbound loop returns when ctx is
	// cancelled or the Signal channel closes, at which point we drain
	// the wait group and return.
	<-runCtx.Done()
	b.wg.Wait()

	b.subsMu.Lock()
	for _, sub := range b.subscriptions {
		sub.cancel()
	}
	b.subscriptions = nil
	b.subsMu.Unlock()
	return nil
}

// Stop requests shutdown. Concurrent Run loops observe the context
// cancellation and exit.
func (b *OrchestratorBot) Stop() error {
	b.cancelMu.Lock()
	cancel := b.cancel
	b.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// inboundLoop reads messages from SignalIO and dispatches them.
func (b *OrchestratorBot) inboundLoop(ctx context.Context) {
	defer b.wg.Done()
	in := b.signal.Incoming()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-in:
			if !ok {
				return
			}
			if err := b.handleInbound(ctx, msg); err != nil {
				b.logger.WithError(err).Warn("signalbridge: handleInbound",
					"conversation_id", msg.ConversationID,
					"sender", msg.SenderACI,
				)
			}
		}
	}
}

// handleInbound processes a single inbound Signal message end-to-end.
func (b *OrchestratorBot) handleInbound(ctx context.Context, msg InboundMessage) error {
	operator, err := b.auth.ResolveOperator(ctx, msg.SenderACI, msg.ConversationID, msg.Kind)
	if err != nil {
		// Unauthorized senders get a one-line explanation.
		reply := "🔒 " + err.Error()
		if IsKind(err, ErrKindUnauthorized) {
			reply = "🔒 not authorized to issue commands: " + err.Error()
		}
		return b.signal.Send(ctx, OutboundMessage{
			ConversationID: msg.ConversationID,
			Kind:           msg.Kind,
			Body:           reply,
			Timestamp:      clockNowMilli(),
		})
	}

	state := b.manager.Get(msg.ConversationID, msg.Kind)
	intent := b.parser.Parse(msg.Body, state.AttachedSessionID != "")

	handler, ok := intentHandlers[intent.Kind]
	if !ok {
		return b.replyUnknown(ctx, msg)
	}
	return handler(b, ctx, msg, *operator, intent)
}

// intentHandler is the shape of per-intent dispatchers.
type intentHandler func(b *OrchestratorBot, ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error

// intentHandlers routes IntentKind → handler.
var intentHandlers = map[IntentKind]intentHandler{
	IntentSpawn:    (*OrchestratorBot).spawnOrDispatch,
	IntentAttach:   (*OrchestratorBot).attachOrDispatch,
	IntentDetach:   (*OrchestratorBot).detachOrDispatch,
	IntentPrompt:   (*OrchestratorBot).promptOrDispatch,
	IntentClose:    (*OrchestratorBot).closeOrDispatch,
	IntentStatus:   (*OrchestratorBot).statusOrDispatch,
	IntentSessions: (*OrchestratorBot).sessionsOrDispatch,
	IntentAgents:   (*OrchestratorBot).agentsOrDispatch,
	IntentWorkflow: (*OrchestratorBot).workflowOrDispatch,
	IntentSettings: (*OrchestratorBot).settingsOrDispatch,
	IntentHelp:     (*OrchestratorBot).helpOrDispatch,
	IntentUnknown:  (*OrchestratorBot).unknownOrDispatch,
}

// The method-value-to-function-pointer trampolines below route map
// dispatch entries to their receiver methods.

func (b *OrchestratorBot) spawnOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	req := &orchestratorSDK.SpawnSessionRequest{
		Backend:      intent.Backend,
		Model:        intent.Model,
		HostAffinity: intent.Host,
		// A chat session is bound to no job and lives between the operator's
		// messages, so it is kept past the idle bound until they close it.
		Keep: true,
	}
	resp, err := b.orchestrator.SpawnSession(ctx, req)
	if err != nil {
		return b.replyError(ctx, msg, "spawn failed: "+err.Error())
	}
	// Auto-attach the newly spawned session to this conversation.
	if err := b.manager.Attach(msg.ConversationID, resp.SessionID, msg.Kind, operator); err != nil {
		return b.replyError(ctx, msg, "attached spawn: "+err.Error())
	}
	b.startEventSubscription(ctx, msg.ConversationID, msg.Kind, resp.SessionID)
	if intent.Goal != "" {
		if _, err := b.orchestrator.PromptSession(ctx, &orchestratorSDK.PromptSessionRequest{
			SessionID: resp.SessionID,
			Prompt:    intent.Goal,
		}); err != nil {
			b.logger.WithError(err).Warn("signalbridge: spawn goal prompt failed", "session_id", resp.SessionID)
			return b.replyError(ctx, msg, fmt.Sprintf("spawned %s session %s but goal prompt failed: %s", resp.Backend, resp.SessionID, err.Error()))
		}
	}
	return b.reply(ctx, msg, fmt.Sprintf("🚀 spawned %s session %s", resp.Backend, resp.SessionID))
}

func (b *OrchestratorBot) attachOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	if err := b.manager.Attach(msg.ConversationID, intent.SessionID, msg.Kind, operator); err != nil {
		return b.replyError(ctx, msg, err.Error())
	}
	b.startEventSubscription(ctx, msg.ConversationID, msg.Kind, intent.SessionID)
	return b.reply(ctx, msg, fmt.Sprintf("🔗 attached to session %s", intent.SessionID))
}

func (b *OrchestratorBot) detachOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	state := b.manager.Get(msg.ConversationID, msg.Kind)
	if state.AttachedSessionID == "" {
		return b.reply(ctx, msg, "(not attached)")
	}
	sid := state.AttachedSessionID
	err := b.manager.Detach(msg.ConversationID)
	// The conversation is detached in memory even when the save failed.
	b.stopEventSubscription(msg.ConversationID)
	if err != nil {
		return b.replyError(ctx, msg, err.Error())
	}
	return b.reply(ctx, msg, fmt.Sprintf("👋 detached from %s", sid))
}

func (b *OrchestratorBot) promptOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	state := b.manager.Get(msg.ConversationID, msg.Kind)
	if state.AttachedSessionID == "" {
		return b.reply(ctx, msg, "(not attached; use `spawn` or `attach <session-id>`)")
	}
	if _, err := b.orchestrator.PromptSession(ctx, &orchestratorSDK.PromptSessionRequest{
		SessionID: state.AttachedSessionID,
		Prompt:    intent.Prompt,
	}); err != nil {
		return b.replyError(ctx, msg, "prompt failed: "+err.Error())
	}
	return nil
}

func (b *OrchestratorBot) closeOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	state := b.manager.Get(msg.ConversationID, msg.Kind)
	if state.AttachedSessionID == "" {
		return b.reply(ctx, msg, "(nothing to close)")
	}
	sid := state.AttachedSessionID
	_, err := b.orchestrator.CloseSession(ctx, &orchestratorSDK.CloseSessionRequest{SessionID: sid})
	if err != nil {
		return b.replyError(ctx, msg, "close failed: "+err.Error())
	}
	_ = b.manager.Detach(msg.ConversationID)
	b.stopEventSubscription(msg.ConversationID)
	return b.reply(ctx, msg, fmt.Sprintf("🛑 closed %s", sid))
}

func (b *OrchestratorBot) statusOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	state := b.manager.Get(msg.ConversationID, msg.Kind)
	if state.AttachedSessionID == "" {
		return b.reply(ctx, msg, "(not attached)")
	}
	resp, err := b.orchestrator.SessionStatus(ctx, &orchestratorSDK.SessionStatusRequest{SessionID: state.AttachedSessionID})
	if err != nil {
		return b.replyError(ctx, msg, err.Error())
	}
	body := fmt.Sprintf("🧭 session %s — %s (%s)", resp.SessionID, resp.Status, resp.Backend)
	return b.reply(ctx, msg, body)
}

func (b *OrchestratorBot) sessionsOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	resp, err := b.orchestrator.ListSessions(ctx, &orchestratorSDK.ListSessionsRequest{})
	if err != nil {
		return b.replyError(ctx, msg, err.Error())
	}
	if resp.Count == 0 {
		return b.reply(ctx, msg, "(no active sessions)")
	}
	var sb strings.Builder
	sb.WriteString("📋 sessions:\n")
	for _, s := range resp.Sessions {
		sb.WriteString(fmt.Sprintf("  • %s — %s (%s)\n", s.SessionID, s.Status, s.Backend))
	}
	return b.reply(ctx, msg, sb.String())
}

func (b *OrchestratorBot) agentsOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	resp, err := b.orchestrator.ListFleetNodes(ctx, &orchestratorSDK.ListFleetNodesRequest{TenantID: operator.TenantID})
	if err != nil {
		return b.replyError(ctx, msg, err.Error())
	}
	if resp.Count == 0 {
		return b.reply(ctx, msg, "(no agents registered)")
	}
	var sb strings.Builder
	sb.WriteString("🤖 agents:\n")
	for _, a := range resp.Nodes {
		sb.WriteString(fmt.Sprintf("  • %s @ %s — %s (%s)\n", a.Name, a.Host, a.Status, a.Backend))
	}
	return b.reply(ctx, msg, sb.String())
}

func (b *OrchestratorBot) workflowOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	req := &orchestratorSDK.StartJobRequest{
		TenantID:     operator.TenantID,
		Description:  "workflow:" + intent.WorkflowName,
		WorkflowName: intent.WorkflowName,
	}
	resp, err := b.orchestrator.StartJob(ctx, req)
	if err != nil {
		return b.replyError(ctx, msg, err.Error())
	}
	return b.reply(ctx, msg, fmt.Sprintf("⏱️ started job %s", resp.JobID))
}

func (b *OrchestratorBot) settingsOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	state := b.manager.Get(msg.ConversationID, msg.Kind)
	if len(intent.Settings) == 0 {
		return b.reply(ctx, msg, renderVerbosityPrefs(state.Verbosity))
	}
	prefs := state.Verbosity
	for k, v := range intent.Settings {
		switch strings.ToLower(k) {
		case "stream_tokens":
			prefs.StreamTokens = yamlish(v)
		case "tool_details":
			prefs.ToolDetails = yamlish(v)
		case "file_ops":
			prefs.FileOps = yamlish(v)
		case "typing_indicators":
			prefs.TypingIndicators = yamlish(v)
		case "read_receipts":
			prefs.ReadReceipts = yamlish(v)
		}
	}
	if err := b.manager.SetVerbosity(msg.ConversationID, msg.Kind, prefs); err != nil {
		return b.replyError(ctx, msg, err.Error())
	}
	return b.reply(ctx, msg, "⚙️ updated:\n"+renderVerbosityPrefs(prefs))
}

func (b *OrchestratorBot) helpOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	return b.reply(ctx, msg, helpText)
}

func (b *OrchestratorBot) unknownOrDispatch(ctx context.Context, msg InboundMessage, operator OperatorIdentity, intent Intent) error {
	return b.replyUnknown(ctx, msg)
}

// startEventSubscription launches a goroutine that forwards the events of
// sessionID to the conversation, unless one does so already.
func (b *OrchestratorBot) startEventSubscription(ctx context.Context, conversationID string, kind ConversationKind, sessionID string) {
	b.subsMu.Lock()
	defer b.subsMu.Unlock()
	var previous <-chan struct{}
	if prev := b.subscriptions[conversationID]; prev != nil {
		if prev.forwards(sessionID) {
			return
		}
		prev.cancel()
		previous = prev.done
	}
	subCtx, cancel := context.WithCancel(ctx)
	sub := &eventSubscription{sessionID: sessionID, cancel: cancel, done: make(chan struct{})}
	b.subscriptions[conversationID] = sub

	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer close(sub.done)
		defer cancel()
		// The previous forwarder may have sent an event that it has not
		// recorded yet. The position is read after it has ended, or that
		// event would be sent twice. The wait has no other exit: this
		// forwarder's own successor relies on it.
		if previous != nil {
			<-previous
		}
		b.forwardEvents(subCtx, conversationID, kind, sessionID)
	}()
}

// forwardEvents subscribes to sessionID from the first event owed to the
// conversation and forwards until the stream ends or ctx is cancelled.
func (b *OrchestratorBot) forwardEvents(ctx context.Context, conversationID string, kind ConversationKind, sessionID string) {
	if ctx.Err() != nil {
		return
	}
	ch, err := b.orchestrator.SubscribeSessionEvents(ctx, &orchestratorSDK.SubscribeSessionEventsRequest{
		TenantID:     b.cfg.TenantID,
		SessionID:    sessionID,
		FromSequence: b.manager.firstOwed(conversationID, sessionID),
		Follow:       true,
	})
	if err != nil {
		b.logger.WithError(err).Warn("signalbridge: subscribe failed",
			"conversation_id", conversationID,
			"session_id", sessionID,
		)
		return
	}
	b.forwardLoop(ctx, conversationID, kind, sessionID, ch)
}

// forwardLoop drains session events to the conversation until the stream
// ends or ctx is cancelled.
func (b *OrchestratorBot) forwardLoop(ctx context.Context, conversationID string, kind ConversationKind, sessionID string, ch <-chan *orchestratorSDK.SessionEventEnvelope) {
	for {
		select {
		case <-ctx.Done():
			return
		case env, ok := <-ch:
			if !ok {
				return
			}
			// Both cases can be ready: nothing is sent after a detach.
			if ctx.Err() != nil {
				return
			}
			if env.Err != nil {
				b.logger.WithError(env.Err).Warn("signalbridge: session event stream failed", "session_id", sessionID)
				return
			}
			// Exactly-once: skip envelopes that were delivered before.
			if b.manager.owes(conversationID, sessionID, env.Sequence) {
				b.forwardEvent(ctx, conversationID, kind, sessionID, env)
			}
		}
	}
}

// forwardEvent sends one event to the conversation and records the outcome.
func (b *OrchestratorBot) forwardEvent(ctx context.Context, conversationID string, kind ConversationKind, sessionID string, env *orchestratorSDK.SessionEventEnvelope) {
	record := b.manager.advanceSessionWatermark
	if err := b.translator.Translate(ctx, conversationID, kind, env); err != nil {
		b.logger.WithError(err).Warn("signalbridge: translate failed",
			"conversation_id", conversationID,
			"session_id", sessionID,
			"sequence", env.Sequence,
		)
		if ctx.Err() != nil {
			// Cut off by a detach or a stop: the position stays before it.
			return
		}
		// An event that cannot be decoded is not owed: sending it again
		// would fail the same way.
		if _, decodeErr := env.Event(); decodeErr == nil {
			record = b.manager.recordUndelivered
		}
	}
	if err := record(conversationID, sessionID, env.Sequence); err != nil {
		b.logger.WithError(err).Warn("signalbridge: delivery position not saved",
			"conversation_id", conversationID,
			"session_id", sessionID,
			"sequence", env.Sequence,
		)
	}
}

// stopEventSubscription cancels the event forwarder of the conversation.
func (b *OrchestratorBot) stopEventSubscription(conversationID string) {
	b.subsMu.Lock()
	defer b.subsMu.Unlock()
	if sub := b.subscriptions[conversationID]; sub != nil {
		sub.stopped = true
		sub.cancel()
	}
}

// reply sends a single text message back to the originating
// conversation.
func (b *OrchestratorBot) reply(ctx context.Context, msg InboundMessage, body string) error {
	return b.signal.Send(ctx, OutboundMessage{
		ConversationID: msg.ConversationID,
		Kind:           msg.Kind,
		Body:           body,
		Timestamp:      clockNowMilli(),
	})
}

// replyError formats err as an operator-visible message.
func (b *OrchestratorBot) replyError(ctx context.Context, msg InboundMessage, body string) error {
	return b.reply(ctx, msg, "❌ "+body)
}

// replyUnknown renders the "unknown command" help reply.
func (b *OrchestratorBot) replyUnknown(ctx context.Context, msg InboundMessage) error {
	return b.reply(ctx, msg, "❓ unknown command — try `help`")
}

// helpText is the static help reply. Kept human-readable.
const helpText = `📘 QuicBaaS Orchestrator Bot

Commands:
  spawn <backend> [on <host>] [with <model>] [for <goal>]
  attach <session-id>
  detach
  prompt <text>                (implicit when attached + plain text)
  close | stop                 close the attached session
  status                       show attached session status
  sessions                     list active sessions
  agents                       list registered agents
  workflow <name>              start a workflow job
  /settings k=v [k=v ...]      adjust per-conversation prefs
  help | ?                     this message

Settings keys: stream_tokens, tool_details, file_ops, typing_indicators, read_receipts.`

// renderVerbosityPrefs renders prefs as an operator-readable summary.
func renderVerbosityPrefs(p VerbosityPrefs) string {
	return fmt.Sprintf(
		"stream_tokens=%v\ntool_details=%v\nfile_ops=%v\ntyping_indicators=%v\nread_receipts=%v",
		p.StreamTokens, p.ToolDetails, p.FileOps, p.TypingIndicators, p.ReadReceipts,
	)
}

// yamlish parses common boolean-ish strings.
func yamlish(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on", "y", "t":
		return true
	}
	return false
}
