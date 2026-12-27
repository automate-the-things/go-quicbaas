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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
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
// At-least-once delivery: an event that was sent stays with the forwarder until
// the control plane has acknowledged it. After a reconnect the forwarder first
// sends those events again, in the order it observed them, and then the ones
// that were never sent. Each event carries an event ID, by which the control
// plane stores an event it receives twice once.
//
// Back-pressure: when the queue fills (defaultQueueSize=1024), the oldest
// event is dropped and a drop counter is incremented so tests / metrics
// can observe slow-consumer conditions. Dropped events NEVER transit to
// the control plane.
type EventForwarder struct {
	serverAddr string
	tokens     oauth2.TokenSource
	tlsConfig  *tls.Config
	logger     interfaces.Logger

	// runID is random for each forwarder. With the count of its events it
	// makes the event IDs.
	runID string

	// mu guards the fields below, and is held while an event is numbered and
	// put into the queue: the queue has the order of the numbers.
	mu       sync.Mutex
	observed uint64
	// seqs is the last sequence number given in each session.
	seqs map[string]uint64
	// latest is the last observed event of each session that is not settled.
	latest map[string]*forwarderEntry
	// sent holds the events that were sent and are not acknowledged, oldest
	// first. It holds at most as many as the queue.
	sent []*forwarderEntry
	// acknowledged counts the events the control plane has answered.
	acknowledged uint64

	// queue holds the events that were never sent.
	queue chan *forwarderEntry
	// room is signalled when an event leaves sent.
	room  chan struct{}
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
		runID:      uuid.NewString(),
		seqs:       map[string]uint64{},
		latest:     map[string]*forwarderEntry{},
		queue:      make(chan *forwarderEntry, size),
		room:       make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}, nil
}

// defaultEventForwarderQueue is the number of events the forwarder will
// buffer in-memory when the control plane is unreachable. Chosen to cover a few
// seconds of moderate assistant-chunk output before dropping; operators
// running at scale can raise it via EventForwarderConfig.QueueSize.
const defaultEventForwarderQueue = 1024

// maxEventMessageBytes is the largest event the control plane's gRPC server
// reads. A larger one would end every stream it is sent on, and the events
// behind it would never arrive.
const maxEventMessageBytes = 10 * 1024 * 1024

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
// reconnect: events that are not sent and acknowledged on that stream are lost,
// and their number is logged. When ctx ends first, Stop gives up: it cancels the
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
// Runtime's SessionEventCallback hook. Assigns the event its event ID and its
// per-session sequence number at enqueue time so ordering reflects the order
// events were observed, not delivered.
//
// Slow-consumer policy: when the queue is full, the oldest pending event
// is evicted and a drop counter is incremented so tests and metrics can
// see when the control plane is not keeping up.
func (f *EventForwarder) ObserveEvent(event *orchestration.SessionEvent) {
	if event == nil {
		return
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.observed++
	if event.EventID == "" {
		event.EventID = f.runID + "-" + strconv.FormatUint(f.observed, 10)
	}
	if event.Sequence == 0 {
		f.seqs[event.SessionID]++
		event.Sequence = f.seqs[event.SessionID]
	}
	entry := &forwarderEntry{event: event, settled: make(chan struct{})}
	f.latest[event.SessionID] = entry
	for {
		select {
		case f.queue <- entry:
			return
		default:
		}
		// Queue full — drop oldest. Only this method fills the queue, under
		// f.mu, so there is room for the new event afterwards.
		select {
		case oldest := <-f.queue:
			f.drops.Add(1)
			f.settle(oldest)
		default:
		}
	}
}

// settle marks entry as one the forwarder is done with: acknowledged, dropped
// or given up. The caller holds f.mu.
func (f *EventForwarder) settle(entry *forwarderEntry) {
	if f.latest[entry.event.SessionID] == entry {
		delete(f.latest, entry.event.SessionID)
	}
	close(entry.settled)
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
// back, and it says nothing about the events that are still on their way. The
// control plane numbers an event itself when it stores it; one of an older
// version stores the node's number.
func (f *EventForwarder) StartAfter(sessionID string, sequence uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seqs[sessionID] < sequence {
		f.seqs[sessionID] = sequence
	}
}

// flushTimeout bounds how long a turn's answer waits for its events.
const flushTimeout = 2 * time.Second

// Flush waits until the control plane has answered every event observed so far
// for a session. The control plane appends its own events once it has the
// turn's answer, and the events of the turn belong before them. It gives up
// after flushTimeout, so a control plane that is not reached delays an answer
// and does not hold it.
func (f *EventForwarder) Flush(ctx context.Context, sessionID string) {
	f.mu.Lock()
	last := f.latest[sessionID]
	f.mu.Unlock()
	if last == nil || !f.started.Load() {
		return
	}
	timeout := time.NewTimer(flushTimeout)
	defer timeout.Stop()
	select {
	case <-last.settled:
	case <-ctx.Done():
	case <-f.stopCh:
	case <-timeout.C:
		f.logger.Warnf("event forwarder: session %s: events up to %d are not acknowledged yet", sessionID, last.event.Sequence)
	}
}

// run is the forwarder's main goroutine. It maintains a persistent bidi
// stream to the control plane; on disconnect, it backs off and re-dials. The
// backoff starts over once a stream has had an event acknowledged. After Stop
// it does not reconnect.
func (f *EventForwarder) run(ctx context.Context) {
	defer close(f.doneCh)
	defer func() {
		f.cancelBackground()
		if unsent := len(f.queue); unsent > 0 && f.stopped.Load() {
			f.logger.Warnf("event forwarder: stopped with %d events not sent", unsent)
		}
		if unanswered := len(f.unacknowledged()); unanswered > 0 && f.stopped.Load() {
			f.logger.Warnf("event forwarder: stopped with %d events sent and not acknowledged", unanswered)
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

		before := f.acknowledgedCount()
		err := f.runOnce(ctx)
		if f.acknowledgedCount() != before {
			backoff = time.Second
		}
		if err != nil {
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

	// Recv goroutine: settles the acknowledged events. runOnce waits for it, so
	// that no acknowledgment of this stream is taken for one of the next.
	recvErrCh := make(chan error, 1)
	recvDone := make(chan struct{})
	go func() {
		defer close(recvDone)
		for {
			ack, err := stream.Recv()
			if err == nil {
				err = f.acknowledge(ack)
			}
			if err != nil {
				recvErrCh <- err
				return
			}
		}
	}()
	defer func() {
		cancel()
		<-recvDone
	}()

	// The events an earlier stream left unacknowledged go first, in order.
	for _, entry := range f.unacknowledged() {
		if err := stream.Send(entry.request); err != nil {
			return streamError("send", err, recvErrCh)
		}
	}

	// Send loop: drain queue events, send over the wire. Errors propagate.
	// After Stop it sends the events that were in the queue at that moment.
	stop, stopping, remaining := f.stopCh, false, 0
	for !stopping || (remaining > 0 && len(f.queue) > 0) {
		queue := f.queue
		if !f.canSend() {
			queue = nil
		}
		select {
		case <-stop:
			stop, stopping, remaining = nil, true, len(f.queue)
		case <-streamCtx.Done():
			return streamCtx.Err()
		case err := <-recvErrCh:
			return recvError(err)
		case <-f.room:
		case entry := <-queue:
			remaining--
			if !f.markSent(entry) {
				continue
			}
			if err := stream.Send(entry.request); err != nil {
				return streamError("send", err, recvErrCh)
			}
		}
	}
	_ = stream.CloseSend()
	// The server ends the stream once it has handled every event.
	select {
	case err := <-recvErrCh:
		return recvError(err)
	case <-streamCtx.Done():
		return streamCtx.Err()
	}
}

// recvError is the result of a stream whose receiving side ended with err. A
// server that ended it in good order is no error.
func recvError(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return &OpError{Op: "recv", Cause: err}
}

// streamError is the result of a stream on which op failed with err. gRPC
// reports a stream the server has ended as a bare io.EOF there; the server's
// status is what the receiving side ends with.
func streamError(op string, err error, recvErrCh <-chan error) error {
	if errors.Is(err, io.EOF) {
		return recvError(<-recvErrCh)
	}
	return &OpError{Op: op, Cause: err}
}

// canSend reports whether one more event may be sent before the control plane
// acknowledges one.
func (f *EventForwarder) canSend() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent) < cap(f.queue)
}

// markSent puts an event taken from the queue at the end of the sent ones,
// before it is sent: from then on it waits for its acknowledgment. It reports
// false for an event the control plane cannot read, which it gives up.
func (f *EventForwarder) markSent(entry *forwarderEntry) bool {
	req, err := pushEventRequest(entry.event)
	if err == nil && proto.Size(req) > maxEventMessageBytes {
		err = ErrForwarderEventTooLarge
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		f.logger.Warnf("event forwarder: session %s: event %d is given up: %v", entry.event.SessionID, entry.event.Sequence, err)
		f.drops.Add(1)
		f.settle(entry)
		return false
	}
	entry.request = req
	f.sent = append(f.sent, entry)
	return true
}

// unacknowledged returns the events that were sent and not acknowledged,
// oldest first.
func (f *EventForwarder) unacknowledged() []*forwarderEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

// acknowledgedCount returns how many events the control plane has answered.
func (f *EventForwarder) acknowledgedCount() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acknowledged
}

// acknowledge settles the oldest sent event with the control plane's answer to
// it. The control plane answers the events of a stream in order, so an answer
// to any other event is an error: the stream ends and the events are sent
// again. An event that is refused is settled too, for it would be refused
// again.
func (f *EventForwarder) acknowledge(ack *pb.PushEventAck) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 || f.sent[0].event.SessionID != ack.GetSessionId() || f.sent[0].event.Sequence != ack.GetSequence() {
		return &ForwarderUnexpectedAckError{SessionID: ack.GetSessionId(), Sequence: ack.GetSequence()}
	}
	if status := ack.GetStatus(); status == "rejected" || status == "gap" {
		f.logger.Warnf("event forwarder: session %s: the control plane did not store event %d: %s: %s",
			ack.GetSessionId(), ack.GetSequence(), status, ack.GetDetail())
	}
	f.settle(f.sent[0])
	f.sent[0] = nil
	f.sent = f.sent[1:]
	f.acknowledged++
	select {
	case f.room <- struct{}{}:
	default:
	}
	return nil
}

// pushEventRequest is the message that carries event.
func pushEventRequest(event *orchestration.SessionEvent) (*pb.PushEventRequest, error) {
	payload, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	return &pb.PushEventRequest{
		SessionId:   event.SessionID,
		TenantId:    event.TenantID,
		Sequence:    event.Sequence,
		PayloadJson: payload,
		EmittedAt:   timestamppb.New(event.Timestamp),
	}, nil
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

// forwarderEntry is one observed event on its way to the control plane.
type forwarderEntry struct {
	event *orchestration.SessionEvent
	// request is the message that carries the event, set when it is first
	// sent: an event sent again is the same message.
	request *pb.PushEventRequest
	// settled is closed once the forwarder is done with the event.
	settled chan struct{}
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

// ErrForwarderEventTooLarge flags an event the control plane cannot read.
var ErrForwarderEventTooLarge = errors.New("agent event forwarder: the event is larger than the control plane reads")

// ForwarderUnexpectedAckError reports an acknowledgment that is not the answer
// to the oldest event sent.
type ForwarderUnexpectedAckError struct {
	// SessionID and Sequence are what the acknowledgment names.
	SessionID string
	Sequence  uint64
}

// Error implements the error interface.
func (e *ForwarderUnexpectedAckError) Error() string {
	return "agent event forwarder: unexpected acknowledgment of event " + strconv.FormatUint(e.Sequence, 10) + " of session " + e.SessionID
}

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
