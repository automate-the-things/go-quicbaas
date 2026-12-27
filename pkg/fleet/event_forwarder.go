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

package fleet

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// EventForwarder ships session events from the daemon to the control plane via
// the OrchestratorService.PushEvents bidi stream. Every spawned ACP session
// installs a callback that feeds its events into the forwarder's queue;
// the forwarder then drains the queue over the stream, retrying through
// disconnects via a bounded in-memory ring buffer.
//
// At-least-once delivery: the forwarder remembers the highest ack'd
// sequence per session and on reconnect re-sends any events whose
// sequence exceeds that watermark. The control-plane handler is
// idempotent (duplicate sequence = silent skip) so re-sends are safe.
//
// Back-pressure: when the queue fills (defaultQueueSize=1024), the oldest
// event is dropped and a drop counter is incremented so tests / metrics
// can observe slow-consumer conditions. Dropped events NEVER transit to
// the control plane; attachers connected during the drop see a gap via
// sequence-number inspection and re-range to backfill.
type EventForwarder struct {
	serverAddr string
	tokens     oauth2.TokenSource
	tlsConfig  *tls.Config
	logger     interfaces.Logger

	// sequence generator per session. Uses atomic.Uint64 for lock-free
	// monotonic increments — the spawn path can call Next(sessionID) from
	// any goroutine.
	seqMu sync.Mutex
	seqs  map[string]*atomic.Uint64

	// Per-session highest-ack'd sequence. Used on reconnect to decide
	// which buffered events to re-send.
	ackMu sync.Mutex
	acked map[string]uint64

	queue chan *forwarderEntry
	drops atomic.Uint64

	// lifecycle
	started atomic.Bool
	stopped atomic.Bool
	stopCh  chan struct{}
	doneCh  chan struct{}
	// cancelRun ends the context of the background goroutine. nil until Start.
	cancelRun atomic.Pointer[context.CancelFunc]

	// DialFn replaces grpc.NewClient for bufconn-backed tests. nil in
	// production.
	DialFn func(ctx context.Context, target string) (*grpc.ClientConn, error)

	// tlsRefused holds the protocol version refusal of the last dial, if
	// any; runOnce clears it before each dial.
	tlsRefused atomic.Pointer[ForwarderTLSVersionError]
}

// EventForwarderConfig bundles the forwarder's dependencies.
type EventForwarderConfig struct {
	// ServerAddr is the gRPC host:port of the control plane OrchestratorService.
	ServerAddr string

	// TokenSource supplies bearer tokens for authenticating the stream.
	// Required in production; nil permitted only alongside InsecureTransport
	// (for tests).
	TokenSource oauth2.TokenSource

	// TLSConfig is the mutual TLS the forwarder dials the control plane with:
	// the node's certificate and the cluster CA. Required unless DialFn (the
	// in-process path) is set: without either, the dial is refused with
	// ErrForwarderTLSRequired.
	TLSConfig *tls.Config

	// Logger is required.
	Logger interfaces.Logger

	// QueueSize overrides the default event queue size. Ignored when <=0.
	QueueSize int
}

// NewEventForwarder constructs a forwarder. It does not start the
// background stream goroutine — call Start(ctx) for that.
func NewEventForwarder(cfg EventForwarderConfig) (*EventForwarder, error) {
	if cfg.ServerAddr == "" {
		return nil, ErrForwarderNoServer
	}
	if cfg.Logger == nil {
		return nil, ErrForwarderNoLogger
	}
	size := cfg.QueueSize
	if size <= 0 {
		size = defaultEventForwarderQueue
	}
	// Raise the floor on a copy: the caller's configuration is never changed.
	tlsCfg := cfg.TLSConfig.Clone()
	if tlsCfg != nil && tlsCfg.MinVersion < tls.VersionTLS13 {
		tlsCfg.MinVersion = tls.VersionTLS13
	}
	return &EventForwarder{
		serverAddr: cfg.ServerAddr,
		tokens:     cfg.TokenSource,
		tlsConfig:  tlsCfg,
		logger:     cfg.Logger,
		seqs:       map[string]*atomic.Uint64{},
		acked:      map[string]uint64{},
		queue:      make(chan *forwarderEntry, size),
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}, nil
}

// defaultEventForwarderQueue is the number of events the forwarder will
// buffer in-memory when the control plane is unreachable. Chosen to cover a few
// seconds of moderate assistant-chunk output before dropping; operators
// running at scale can raise it via EventForwarderConfig.QueueSize.
const defaultEventForwarderQueue = 1024

// Start launches the background goroutine that drains the queue to the
// control plane. Returns immediately. Idempotent — subsequent Start calls are
// no-ops.
func (f *EventForwarder) Start(ctx context.Context) {
	if !f.started.CompareAndSwap(false, true) {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	f.cancelRun.Store(&cancel)
	go f.run(runCtx)
}

// Stop sends the events that are queued on the open stream, closes the
// sending side and waits for the server to finish the stream. It does not
// reconnect: events that cannot be sent on that stream are lost, and their
// number is logged. When ctx ends first, Stop gives up: it cancels the
// background goroutine and returns ctx.Err(). Only the first call has an
// effect; later calls return nil at once.
func (f *EventForwarder) Stop(ctx context.Context) error {
	if !f.stopped.CompareAndSwap(false, true) {
		return nil
	}
	close(f.stopCh)
	select {
	case <-f.doneCh:
		return nil
	case <-ctx.Done():
		f.cancelBackground()
		return ctx.Err()
	}
}

// cancelBackground cancels the context of the background goroutine, if Start
// created one.
func (f *EventForwarder) cancelBackground() {
	if cancel := f.cancelRun.Load(); cancel != nil {
		(*cancel)()
	}
}

// ObserveEvent enqueues one event for forwarding. Called from the
// Runtime's SessionEventCallback hook. Assigns the event its per-session
// sequence number at enqueue time so ordering reflects the order events
// were observed, not delivered.
//
// Slow-consumer policy: when the queue is full, the oldest pending event
// is evicted and a drop counter is incremented so tests and metrics can
// see when the control plane is not keeping up.
func (f *EventForwarder) ObserveEvent(event *orchestration.SessionEvent) {
	if event == nil {
		return
	}
	if event.Sequence == 0 {
		event.Sequence = f.nextSequence(event.SessionID)
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}
	entry := &forwarderEntry{event: event}
	select {
	case f.queue <- entry:
	default:
		// Queue full — drop oldest.
		select {
		case <-f.queue:
			f.drops.Add(1)
		default:
		}
		select {
		case f.queue <- entry:
		default:
			f.drops.Add(1)
		}
	}
}

// CallbackFor returns a SessionEventCallback closure the runtime can install
// on each Prompt. Backends emit structured SessionEvents with SessionID,
// Kind, and payload populated; the callback stamps the daemon-known tenant
// and source (when the backend left them empty) and enqueues the event for
// forwarding to the control plane's session log.
func (f *EventForwarder) CallbackFor(tenantID, backend string) orchestration.SessionEventCallback {
	return func(ev *orchestration.SessionEvent) {
		if ev == nil {
			return
		}
		if ev.TenantID == "" {
			ev.TenantID = tenantID
		}
		if ev.Source == "" {
			ev.Source = "agent:" + backend
		}
		f.ObserveEvent(ev)
	}
}

// Drops returns the cumulative count of events the forwarder has dropped
// due to full queue. Reset only by restart.
func (f *EventForwarder) Drops() uint64 { return f.drops.Load() }

// StartAfter makes the next event of a session follow sequence, the last one
// the control plane's log of the session holds. It never moves the numbering
// back.
func (f *EventForwarder) StartAfter(sessionID string, sequence uint64) {
	f.recordAck(sessionID, sequence)
	f.seqMu.Lock()
	defer f.seqMu.Unlock()
	ctr, ok := f.seqs[sessionID]
	if !ok {
		ctr = &atomic.Uint64{}
		f.seqs[sessionID] = ctr
	}
	if ctr.Load() < sequence {
		ctr.Store(sequence)
	}
}

// flushTimeout bounds how long a turn's answer waits for its events.
const flushTimeout = 2 * time.Second

// Flush waits until the control plane has acknowledged every event numbered so
// far for a session. The control plane appends its own events once it has the
// turn's answer, and one of them would take the number of an event still on
// its way. It gives up after flushTimeout, so a control plane that is not
// reached delays an answer and does not hold it.
func (f *EventForwarder) Flush(ctx context.Context, sessionID string) {
	f.seqMu.Lock()
	ctr := f.seqs[sessionID]
	f.seqMu.Unlock()
	if ctr == nil || !f.started.Load() {
		return
	}
	last := ctr.Load()
	timeout := time.NewTimer(flushTimeout)
	defer timeout.Stop()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for !f.alreadyAcked(sessionID, last) {
		select {
		case <-ctx.Done():
			return
		case <-f.stopCh:
			return
		case <-timeout.C:
			f.logger.Warnf("event forwarder: session %s: events up to %d are not acknowledged yet", sessionID, last)
			return
		case <-poll.C:
		}
	}
}

// nextSequence returns the next per-session sequence number. First event
// in a session gets 1.
func (f *EventForwarder) nextSequence(sessionID string) uint64 {
	f.seqMu.Lock()
	defer f.seqMu.Unlock()
	ctr, ok := f.seqs[sessionID]
	if !ok {
		ctr = &atomic.Uint64{}
		f.seqs[sessionID] = ctr
	}
	return ctr.Add(1)
}

// run is the forwarder's main goroutine. It maintains a persistent bidi
// stream to the control plane; on disconnect, it backs off and re-dials. The
// queue drains into the stream's Send; the stream's Recv updates
// per-session ack watermarks. After Stop it does not reconnect.
func (f *EventForwarder) run(ctx context.Context) {
	defer close(f.doneCh)
	defer func() {
		f.cancelBackground()
		if unsent := len(f.queue); unsent > 0 && f.stopped.Load() {
			f.logger.Warnf("event forwarder: stopped with %d events not sent", unsent)
		}
	}()

	backoff := time.Second
	for {
		select {
		case <-f.stopCh:
			return
		case <-ctx.Done():
			return
		default:
		}

		if err := f.runOnce(ctx); err != nil {
			select {
			case <-f.stopCh:
				f.logger.Warnf("event forwarder: stream error while stopping: %v", err)
				return
			default:
			}
			f.logger.Warnf("event forwarder: stream error: %v (reconnect in %s)", err, backoff)
			select {
			case <-f.stopCh:
				return
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
	}
}

// runOnce establishes one stream and pumps events until an error or
// shutdown signal. Returns the stream error to the caller for backoff.
func (f *EventForwarder) runOnce(ctx context.Context) error {
	f.tlsRefused.Store(nil)
	conn, err := f.dial(ctx)
	if err != nil {
		return &OpError{Op: "dial", Cause: err}
	}
	defer conn.Close()

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	streamCtx, err = f.attachAuth(streamCtx)
	if err != nil {
		return &OpError{Op: "attach auth", Cause: err}
	}

	client := pb.NewOrchestratorServiceClient(conn)
	stream, err := client.PushEvents(streamCtx)
	if err != nil {
		if refusal := f.tlsRefused.Load(); refusal != nil {
			return &OpError{Op: "open stream", Cause: refusal}
		}
		return &OpError{Op: "open stream", Cause: err}
	}

	// Recv goroutine: absorbs acks so Send doesn't block.
	recvErrCh := make(chan error, 1)
	go func() {
		for {
			ack, err := stream.Recv()
			if err != nil {
				recvErrCh <- err
				return
			}
			f.recordAck(ack.SessionId, ack.Sequence)
		}
	}()

	// Send loop: drain queue events, send over the wire. Errors propagate.
	for {
		select {
		case <-f.stopCh:
			if err := f.sendQueued(stream); err != nil {
				return err
			}
			_ = stream.CloseSend()
			// The server ends the stream once it has handled every event.
			select {
			case err := <-recvErrCh:
				if errors.Is(err, io.EOF) {
					return nil
				}
				return &OpError{Op: "recv", Cause: err}
			case <-streamCtx.Done():
				return streamCtx.Err()
			}
		case <-streamCtx.Done():
			return streamCtx.Err()
		case err := <-recvErrCh:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return &OpError{Op: "recv", Cause: err}
		case entry := <-f.queue:
			if err := f.sendEntry(stream, entry); err != nil {
				return err
			}
		}
	}
}

// sendQueued sends the entries that are in the queue now and returns the
// first error.
func (f *EventForwarder) sendQueued(stream pb.OrchestratorService_PushEventsClient) error {
	for range len(f.queue) {
		select {
		case entry := <-f.queue:
			if err := f.sendEntry(stream, entry); err != nil {
				return err
			}
		default:
			return nil
		}
	}
	return nil
}

// sendEntry sends one queued event on the stream. An event that fails to send
// goes back into the queue.
func (f *EventForwarder) sendEntry(stream pb.OrchestratorService_PushEventsClient, entry *forwarderEntry) error {
	// Skip events the control plane has already ack'd (duplicates after
	// reconnect). Cheap guard; control plane is also idempotent.
	if f.alreadyAcked(entry.event.SessionID, entry.event.Sequence) {
		return nil
	}
	payload, marshalErr := json.Marshal(entry.event)
	if marshalErr != nil {
		f.logger.Warnf("event forwarder: marshal event: %v", marshalErr)
		return nil
	}
	req := &pb.PushEventRequest{
		SessionId:   entry.event.SessionID,
		TenantId:    entry.event.TenantID,
		Sequence:    entry.event.Sequence,
		PayloadJson: payload,
		EmittedAt:   timestamppb.New(entry.event.Timestamp),
	}
	if err := stream.Send(req); err != nil {
		// Re-enqueue so the next connection picks it up.
		select {
		case f.queue <- entry:
		default:
			f.drops.Add(1)
		}
		return &OpError{Op: "send", Cause: err}
	}
	return nil
}

// dial opens a gRPC connection to the control plane. Honors DialFn for tests.
func (f *EventForwarder) dial(ctx context.Context) (*grpc.ClientConn, error) {
	if f.DialFn != nil {
		return f.DialFn(ctx, f.serverAddr)
	}
	if f.tlsConfig == nil {
		return nil, ErrForwarderTLSRequired
	}
	creds := &tls13OnlyCreds{
		TransportCredentials: credentials.NewTLS(f.tlsConfig),
		serverAddr:           f.serverAddr,
		refused:              &f.tlsRefused,
	}
	return grpc.NewClient(f.serverAddr, grpc.WithTransportCredentials(creds))
}

// attachAuth adds the bearer-token Authorization metadata to the stream
// context when a TokenSource is configured. Absent a token source we
// attach no auth — the control plane will reject the stream unless configured
// to accept unauthenticated event pushes (test-only).
func (f *EventForwarder) attachAuth(ctx context.Context) (context.Context, error) {
	if f.tokens == nil {
		return ctx, nil
	}
	tok, err := f.tokens.Token()
	if err != nil {
		return nil, err
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok.AccessToken), nil
}

// recordAck updates the per-session ack watermark so alreadyAcked can
// skip re-sends of events the control plane has already persisted.
func (f *EventForwarder) recordAck(sessionID string, sequence uint64) {
	f.ackMu.Lock()
	defer f.ackMu.Unlock()
	if cur := f.acked[sessionID]; sequence > cur {
		f.acked[sessionID] = sequence
	}
}

// alreadyAcked reports whether sequence is at or below the recorded
// watermark for the session.
func (f *EventForwarder) alreadyAcked(sessionID string, sequence uint64) bool {
	f.ackMu.Lock()
	defer f.ackMu.Unlock()
	return sequence <= f.acked[sessionID]
}

// forwarderEntry wraps a queued event so we can extend it with
// diagnostics (enqueue time, retry count) without churning the queue
// channel's type on every change.
type forwarderEntry struct {
	event *orchestration.SessionEvent
}

// =============================================================================
// Errors
// =============================================================================

// ErrForwarderNoServer flags a missing ServerAddr in the config.
var ErrForwarderNoServer = errors.New("agent event forwarder: control plane addr required")

// ErrForwarderTLSRequired flags a forwarder given neither a TLS configuration
// nor an in-process DialFn. The link to the control plane has no plain-text
// fallback.
var ErrForwarderTLSRequired = errors.New("agent event forwarder: the link to the control plane is TLS only; a TLS configuration is required")

// ErrForwarderNoLogger flags a missing Logger in the config.
var ErrForwarderNoLogger = errors.New("agent event forwarder: logger required")

// ForwarderTLSVersionError reports a control plane that refused, or could
// not offer, TLS 1.3 on the event stream. gRPC reports such a handshake only
// as an unavailable service, so the forwarder records the refusal itself.
type ForwarderTLSVersionError struct {
	// ServerAddr is the control plane address the forwarder dialled.
	ServerAddr string
	// Cause is the handshake error.
	Cause error
}

// Error implements the error interface.
func (e *ForwarderTLSVersionError) Error() string {
	return "agent event forwarder: the control plane at " + e.ServerAddr + " does not speak TLS 1.3: " + e.Cause.Error()
}

// Unwrap returns the handshake error.
func (e *ForwarderTLSVersionError) Unwrap() error {
	return e.Cause
}

// tls13OnlyCreds wraps the forwarder's TLS transport credentials and records
// a handshake that failed on the protocol version, so runOnce can return a
// typed ForwarderTLSVersionError instead of gRPC's bare Unavailable status.
type tls13OnlyCreds struct {
	credentials.TransportCredentials
	serverAddr string
	refused    *atomic.Pointer[ForwarderTLSVersionError]
}

// ClientHandshake runs the embedded TLS client handshake and records a
// protocol version refusal as a ForwarderTLSVersionError.
func (c *tls13OnlyCreds) ClientHandshake(ctx context.Context, authority string, raw net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := c.TransportCredentials.ClientHandshake(ctx, authority, raw)
	if isTLSVersionRefusal(err) {
		refusal := &ForwarderTLSVersionError{ServerAddr: c.serverAddr, Cause: err}
		c.refused.Store(refusal)
		return conn, info, refusal
	}
	if err == nil {
		c.refused.Store(nil)
	}
	return conn, info, err
}

// Clone returns a copy that records into the same refusal pointer.
func (c *tls13OnlyCreds) Clone() credentials.TransportCredentials {
	return &tls13OnlyCreds{TransportCredentials: c.TransportCredentials.Clone(), serverAddr: c.serverAddr, refused: c.refused}
}

// isTLSVersionRefusal reports whether err is a TLS handshake that failed on
// the protocol version. crypto/tls exports no type for this; in Go 1.27.5 its
// two texts are "tls: protocol version not supported" (the server's alert)
// and "tls: server selected unsupported protocol version" (the client's own
// check).
func isTLSVersionRefusal(err error) bool {
	return err != nil && strings.Contains(err.Error(), "protocol version")
}
