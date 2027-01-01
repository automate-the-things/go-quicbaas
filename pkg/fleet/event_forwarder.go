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
	"fmt"
	"io"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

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
// installs a callback that feeds its events into the forwarder's queue; the
// forwarder drains the queue over the stream and reconnects when it breaks.
//
// At-least-once delivery: an event that was sent is kept until the control
// plane answers "ok". It is sent again, before newer events of its session,
//   - on the next stream, when the stream broke before the answer. This is no
//     refusal and goes on for as long as it takes;
//   - at once, when the control plane answers that its log expects a lower
//     number;
//   - after a pause, when the control plane refuses it. The first pause is one
//     second and each further one is twice as long.
//
// Each event carries an event ID, given when it is observed and kept over
// every resend. The control plane finds an event it receives twice by that ID
// and stores it once, so sending an event again is safe.
//
// Refused on the node: an event without a session or tenant ID, one that
// cannot be marshalled and one larger than the control plane reads can never
// be stored. They are not sent; a warning gives the reason.
//
// Giving up: an event refused six times is abandoned with a warning. The
// session's next events then get one attempt each until one is stored, so
// that a session the control plane cannot store does not hold up the node.
//
// Back-pressure: at most as many events as the queue holds wait for an
// answer. Beyond that the queue fills, and when it is full its oldest event is
// dropped.
//
// Numbers: an event gets its number in the control plane's log when it is
// sent. An event that is dropped, abandoned or refused on the node never uses
// one up, so it leaves no gap in the numbers: a reader of the log cannot see
// that it is missing. Drops counts all of them. StartAfter makes a session's
// numbers follow the end of the control plane's log of it.
//
// Flush waits until the forwarder is done with every event of a session it
// has observed: stored, abandoned, dropped or refused on the node.
type EventForwarder struct {
	serverAddr string
	tokens     oauth2.TokenSource
	tlsConfig  *tls.Config
	logger     interfaces.Logger

	// runID is random for each forwarder. With the count of the events it has
	// observed it makes their event IDs.
	runID    string
	observed atomic.Uint64

	// unsettled holds, per session, the observed events the forwarder is not
	// done with yet. Flush waits for them.
	flushMu   sync.Mutex
	unsettled map[string]map[*forwarderEntry]struct{}

	// sequence generator per session. Uses atomic.Uint64 for lock-free
	// monotonic increments — the spawn path can call Next(sessionID) from
	// any goroutine.
	seqMu sync.Mutex
	seqs  map[string]*atomic.Uint64

	// Per-session highest-ack'd sequence. The session's next event is sent
	// under the number after it. StartAfter raises it from another goroutine,
	// so it is read and written under ackMu.
	ackMu sync.Mutex
	acked map[string]uint64

	queue chan *forwarderEntry
	drops atomic.Uint64

	// sessions holds the sessions with unanswered events or in the one-attempt
	// mode, and unacked counts the unanswered events of all of them. Both
	// outlive a stream and belong to the run goroutine alone.
	sessions map[string]*forwarderSession
	unacked  int

	// retryPause is the pause before the first retry of a refused event. Each
	// further pause is twice the one before.
	retryPause time.Duration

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
		unsettled:  map[string]map[*forwarderEntry]struct{}{},
		seqs:       map[string]*atomic.Uint64{},
		acked:      map[string]uint64{},
		queue:      make(chan *forwarderEntry, size),
		sessions:   map[string]*forwarderSession{},
		retryPause: forwarderRetryPause,
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}, nil
}

// defaultEventForwarderQueue is the number of events the forwarder will
// buffer in-memory when the control plane is unreachable. Chosen to cover a few
// seconds of moderate assistant-chunk output before dropping; operators
// running at scale can raise it via EventForwarderConfig.QueueSize.
const defaultEventForwarderQueue = 1024

// forwarderRetries is how often an event the control plane refused is sent
// again before it is abandoned. With forwarderRetryPause this bridges a fault
// of the control plane's storage of about half a minute.
const forwarderRetries = 5

// forwarderRetryPause is the pause before the first retry of a refused event.
const forwarderRetryPause = time.Second

// maxPushRequestBytes is the largest message the control plane's gRPC server
// reads: grpc.MaxRecvMsgSize in pkg/server/lifecycle.go. A larger one ends the
// stream each time it is sent.
const maxPushRequestBytes = 10 * 1024 * 1024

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

// Stop sends the events that are queued on the open stream, waits until the
// control plane has answered every event, retries included, closes the sending
// side and waits for the server to finish the stream. It does not reconnect:
// events that are not stored over that stream are lost, and their number is
// logged. When ctx ends first, Stop gives up: it cancels the background
// goroutine and returns ctx.Err(). Only the first call has an effect; later
// calls return nil at once.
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
// Runtime's SessionEventCallback hook. Assigns the event its event ID, its
// per-session sequence number and its timestamp when it has none. That number says in which
// order the events were observed; the number in the control plane's log is
// given when the event is sent, and differs once an event was dropped.
//
// Slow-consumer policy: when the queue is full, the oldest pending event
// is evicted and a drop counter is incremented so tests and metrics can
// see when the control plane is not keeping up.
func (f *EventForwarder) ObserveEvent(event *orchestration.SessionEvent) {
	if event == nil {
		return
	}
	if event.EventID == "" {
		event.EventID = f.runID + "-" + strconv.FormatUint(f.observed.Add(1), 10)
	}
	if event.Sequence == 0 {
		event.Sequence = f.nextSequence(event.SessionID)
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}
	entry := &forwarderEntry{event: event, settled: make(chan struct{})}
	f.track(entry)
	select {
	case f.queue <- entry:
	default:
		// Queue full — drop oldest.
		select {
		case oldest := <-f.queue:
			f.drops.Add(1)
			f.settle(oldest)
		default:
		}
		select {
		case f.queue <- entry:
		default:
			f.drops.Add(1)
			f.settle(entry)
		}
	}
}

// track records entry as an event of its session the forwarder is not done
// with.
func (f *EventForwarder) track(entry *forwarderEntry) {
	f.flushMu.Lock()
	defer f.flushMu.Unlock()
	id := entry.event.SessionID
	pending, ok := f.unsettled[id]
	if !ok {
		pending = map[*forwarderEntry]struct{}{}
		f.unsettled[id] = pending
	}
	pending[entry] = struct{}{}
}

// settle marks entry as one the forwarder is done with: stored, abandoned,
// dropped or refused on the node. It releases a Flush that waits for it.
func (f *EventForwarder) settle(entry *forwarderEntry) {
	f.flushMu.Lock()
	defer f.flushMu.Unlock()
	id := entry.event.SessionID
	pending := f.unsettled[id]
	if _, ok := pending[entry]; !ok {
		return
	}
	delete(pending, entry)
	if len(pending) == 0 {
		delete(f.unsettled, id)
	}
	close(entry.settled)
}

// StartAfter makes the next event of a session follow sequence, the last one
// the control plane's log of the session holds: it raises the session's
// acknowledged number. It never moves the numbering back, and it says nothing
// about the events that are still on their way: each of those is answered
// under the number it was sent with. The control plane numbers an event itself
// when it stores it; one of an older version stores the node's number.
func (f *EventForwarder) StartAfter(sessionID string, sequence uint64) {
	f.recordAck(sessionID, sequence)
}

// flushTimeout bounds how long a turn's answer waits for its events.
const flushTimeout = 2 * time.Second

// Flush waits until the forwarder is done with every event observed so far for
// a session: stored, abandoned, dropped or refused on the node. The control
// plane appends its own events once it has the turn's answer, and the events of
// the turn belong before them. It gives up after flushTimeout, so a control
// plane that is not reached delays an answer and does not hold it.
func (f *EventForwarder) Flush(ctx context.Context, sessionID string) {
	if !f.started.Load() {
		return
	}
	f.flushMu.Lock()
	waits := make([]<-chan struct{}, 0, len(f.unsettled[sessionID]))
	for entry := range f.unsettled[sessionID] {
		waits = append(waits, entry.settled)
	}
	f.flushMu.Unlock()
	if len(waits) == 0 {
		return
	}
	timeout := time.NewTimer(flushTimeout)
	defer timeout.Stop()
	for _, settled := range waits {
		select {
		case <-settled:
		case <-ctx.Done():
			return
		case <-f.stopCh:
			return
		case <-timeout.C:
			f.logger.Warnf("event forwarder: session %s: events are not stored yet", sessionID)
			return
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

// Drops returns the cumulative count of events the forwarder has given up:
// those dropped from a full queue, those the control plane refused for good and
// those refused on the node. Reset only by restart.
func (f *EventForwarder) Drops() uint64 { return f.drops.Load() }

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
// stream to the control plane; on disconnect, it backs off and re-dials.
// Events without an answer are kept across streams and sent again on the next
// one. After Stop it does not reconnect.
func (f *EventForwarder) run(ctx context.Context) {
	defer close(f.doneCh)
	defer func() {
		f.cancelBackground()
		if unsent := len(f.queue) + f.unacked; unsent > 0 && f.stopped.Load() {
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

	return f.newStream(streamCtx, stream).pump(streamCtx)
}

// forwarderSession is the delivery state of one session.
type forwarderSession struct {
	id string
	// unacked are the events without an "ok", oldest first. The i-th one is
	// sent under the session's ack'd number + 1 + i. One already on the stream
	// keeps the number it was sent with when StartAfter raises that number.
	unacked []*forwarderEntry
	// sent is how many of unacked are on the current stream.
	sent int
	// stale is how many answers of the current stream belong to events sent
	// behind a refused one. They are ignored: those events are sent again.
	stale int
	// attempts is how often the first event was refused, and nextAttempt when
	// it may be sent again.
	attempts    int
	nextAttempt time.Time
	// oneAttempt is set once an event was abandoned, until one is stored.
	oneAttempt bool
}

// removeUnacked takes the i-th unanswered event out of the session. The
// forwarder is done with it: stored, abandoned or refused on the node.
func (f *EventForwarder) removeUnacked(s *forwarderSession, i int) {
	f.settle(s.unacked[i])
	s.unacked = slices.Delete(s.unacked, i, i+1)
	f.unacked--
	if len(s.unacked) == 0 && !s.oneAttempt {
		delete(f.sessions, s.id)
	}
}

// addUnacked puts an entry from the queue behind the unanswered events of its
// session.
func (f *EventForwarder) addUnacked(entry *forwarderEntry) *forwarderSession {
	id := entry.event.SessionID
	s, ok := f.sessions[id]
	if !ok {
		s = &forwarderSession{id: id}
		f.sessions[id] = s
	}
	s.unacked = append(s.unacked, entry)
	f.unacked++
	return s
}

// handleAck applies one answer to the oldest unanswered event its session has
// on the stream. It returns the session, or nil when the answer belongs to no
// event.
func (f *EventForwarder) handleAck(ack *pb.PushEventAck) *forwarderSession {
	s, ok := f.sessions[ack.SessionId]
	switch {
	case !ok:
		return nil
	case s.stale > 0:
		s.stale--
		return s
	case s.sent == 0:
		return nil
	}

	switch {
	case ack.Status == ackStatusOK && ack.Sequence == s.unacked[0].sentAs:
		f.recordAck(s.id, ack.Sequence)
		s.sent--
		s.attempts = 0
		s.nextAttempt = time.Time{}
		s.oneAttempt = false
		f.removeUnacked(s, 0)
	case ack.Status == ackStatusGap:
		if f.alreadyAcked(s.id, ack.AcceptedSeq+1) {
			f.logger.Warnf("event forwarder: the control plane's log of session %s ends at event %d, behind event %d which it acknowledged",
				s.id, ack.AcceptedSeq, f.lastAcked(s.id))
		}
		f.resetAck(s.id, ack.AcceptedSeq)
		f.refused(s, ack, 0)
	default:
		// AcceptedSeq means nothing here: it can be 0 for a log with events.
		f.refused(s, ack, f.retryPause<<s.attempts)
	}
	return s
}

// refused counts a failed attempt of the session's first event, which may be
// sent again after pause. When it has no attempt left it is abandoned, and the
// next event takes its number.
func (f *EventForwarder) refused(s *forwarderSession, ack *pb.PushEventAck, pause time.Duration) {
	// The control plane answers "gap" to everything sent behind this event.
	s.stale = s.sent - 1
	s.sent = 0
	s.attempts++
	if s.attempts <= forwarderRetries && !s.oneAttempt {
		s.nextAttempt = time.Now().Add(pause)
		return
	}
	f.drops.Add(1)
	f.logger.Warnf("event forwarder: gave up event %d (%s) of session %s after %d attempts: control plane answered %q: %s",
		ack.Sequence, s.unacked[0].event.Kind, s.id, s.attempts, ack.Status, ack.Detail)
	s.attempts = 0
	s.nextAttempt = time.Time{}
	s.oneAttempt = true
	f.removeUnacked(s, 0)
}

// The answers of the control plane that are not a refusal. Every other status
// is one.
const (
	ackStatusOK  = "ok"
	ackStatusGap = "gap"
)

// forwarderStream pumps events over one stream.
type forwarderStream struct {
	f      *EventForwarder
	stream pb.OrchestratorService_PushEventsClient
	// acks has room for every answer that can be outstanding, so the receive
	// goroutine never blocks on it.
	acks    chan *pb.PushEventAck
	recvErr chan error
	// retry fires when the next refused event may be sent again.
	retry *time.Timer
	// closed is set once the sending side is closed.
	closed bool
}

// newStream prepares the forwarder's state for a new stream and starts the
// goroutine that receives its acks.
func (f *EventForwarder) newStream(ctx context.Context, stream pb.OrchestratorService_PushEventsClient) *forwarderStream {
	for _, s := range f.sessions {
		s.sent, s.stale = 0, 0
	}
	st := &forwarderStream{
		f:       f,
		stream:  stream,
		acks:    make(chan *pb.PushEventAck, cap(f.queue)+1),
		recvErr: make(chan error, 1),
		retry:   time.NewTimer(0),
	}
	st.retry.Stop()
	go st.receive(ctx)
	return st
}

// receive passes the acks to pump until the stream ends.
func (st *forwarderStream) receive(ctx context.Context) {
	for {
		ack, err := st.stream.Recv()
		if err != nil {
			st.recvErr <- err
			return
		}
		select {
		case st.acks <- ack:
		case <-ctx.Done():
			return
		}
	}
}

// pump sends events and handles their acks until the stream ends. After Stop
// it goes on until the queue is empty and every event is answered, closes the
// sending side and waits for the server to end the stream.
func (st *forwarderStream) pump(ctx context.Context) error {
	defer st.retry.Stop()

	stopCh := st.f.stopCh
	err := st.sendAll()
	for err == nil {
		if stopCh == nil && !st.closed && len(st.f.queue) == 0 && st.f.unacked == 0 {
			_ = st.stream.CloseSend()
			st.closed = true
		}
		st.armRetry()
		select {
		case <-stopCh:
			stopCh = nil
		case <-ctx.Done():
			st.handleReceived()
			return ctx.Err()
		case recvErr := <-st.recvErr:
			st.handleReceived()
			if errors.Is(recvErr, io.EOF) {
				return nil
			}
			return &OpError{Op: "recv", Cause: recvErr}
		case ack := <-st.acks:
			if s := st.f.handleAck(ack); s != nil {
				err = st.send(s)
			}
		case <-st.retry.C:
			err = st.sendAll()
		case entry := <-st.source():
			if reason := unsendable(entry.event); reason != "" {
				st.f.refuseOnNode(entry.event, reason)
				st.f.settle(entry)
				continue
			}
			err = st.send(st.f.addUnacked(entry))
		}
	}

	// A failed Send means the stream has ended. The acks that arrived before
	// its end still count, and the receiver knows why it ended.
	select {
	case recvErr := <-st.recvErr:
		if !errors.Is(recvErr, io.EOF) {
			err = errors.Join(err, &OpError{Op: "recv", Cause: recvErr})
		}
	case <-ctx.Done():
	}
	st.handleReceived()
	return err
}

// source is the queue, or nil while no entry may be taken from it.
func (st *forwarderStream) source() <-chan *forwarderEntry {
	if st.closed || st.f.unacked >= cap(st.f.queue) {
		return nil
	}
	return st.f.queue
}

// handleReceived handles the acks that have arrived, without sending.
func (st *forwarderStream) handleReceived() {
	for {
		select {
		case ack := <-st.acks:
			st.f.handleAck(ack)
		default:
			return
		}
	}
}

// armRetry sets the timer to the earliest next attempt of all sessions.
func (st *forwarderStream) armRetry() {
	var next time.Time
	if !st.closed {
		for _, s := range st.f.sessions {
			// A session with stale answers is looked at when the last arrives.
			waits := len(s.unacked) > 0 && s.sent == 0 && s.stale == 0
			if waits && (next.IsZero() || s.nextAttempt.Before(next)) {
				next = s.nextAttempt
			}
		}
	}
	if next.IsZero() {
		st.retry.Stop()
		return
	}
	st.retry.Reset(time.Until(next))
}

// sendAll sends the events of every session that may be sent now.
func (st *forwarderStream) sendAll() error {
	for _, s := range st.f.sessions {
		if err := st.send(s); err != nil {
			return err
		}
	}
	return nil
}

// send sends the session's events that are not on the stream yet, oldest
// first. While the first one has been refused, or the session is in the
// one-attempt mode, it goes alone: what is sent behind it would only have to
// be sent again. An event stays in unacked when it fails to send.
func (st *forwarderStream) send(s *forwarderSession) error {
	for !st.closed && s.stale == 0 && s.sent < len(s.unacked) {
		alone := s.attempts > 0 || s.oneAttempt
		if (alone && s.sent > 0) || time.Now().Before(s.nextAttempt) {
			return nil
		}
		event := s.unacked[s.sent].event
		req, err := pushRequest(event, st.f.lastAcked(s.id)+1+uint64(s.sent))
		if err != nil {
			// The event was changed after unsendable had checked it.
			st.f.refuseOnNode(event, err.Error())
			st.f.removeUnacked(s, s.sent)
			continue
		}
		if err := st.stream.Send(req); err != nil {
			return &OpError{Op: "send", Cause: err}
		}
		s.unacked[s.sent].sentAs = req.Sequence
		s.sent++
	}
	return nil
}

// unsendable returns why the control plane can never store the event, or "".
func unsendable(event *orchestration.SessionEvent) string {
	switch {
	case event.SessionID == "":
		return "no session ID"
	case event.TenantID == "":
		return "no tenant ID"
	case !utf8.ValidString(event.SessionID) || !utf8.ValidString(event.TenantID):
		return "the session or tenant ID is not valid UTF-8"
	}
	// Measured with the longest number, so that the one it is sent under
	// cannot push it over the limit.
	req, err := pushRequest(event, math.MaxUint64)
	if err != nil {
		return err.Error()
	}
	if size := proto.Size(req); size > maxPushRequestBytes {
		return fmt.Sprintf("the request of %d bytes is above the limit of %d", size, maxPushRequestBytes)
	}
	return ""
}

// refuseOnNode counts and logs an event that is not sent. The event's content
// stays out of the log.
func (f *EventForwarder) refuseOnNode(event *orchestration.SessionEvent, reason string) {
	f.drops.Add(1)
	f.logger.Warnf("event forwarder: event (%s) of session %q cannot be stored and is not sent: %s",
		event.Kind, event.SessionID, reason)
}

// pushRequest builds the request that sends event under the given number. It
// works on a copy: other code holds the same event.
func pushRequest(event *orchestration.SessionEvent, sequence uint64) (*pb.PushEventRequest, error) {
	numbered := *event
	numbered.Sequence = sequence
	payload, err := json.Marshal(&numbered)
	if err != nil {
		return nil, err
	}
	return &pb.PushEventRequest{
		SessionId:   numbered.SessionID,
		TenantId:    numbered.TenantID,
		Sequence:    sequence,
		PayloadJson: payload,
		EmittedAt:   timestamppb.New(numbered.Timestamp),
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

// recordAck raises the per-session ack watermark to the number of an event
// the control plane has stored.
func (f *EventForwarder) recordAck(sessionID string, sequence uint64) {
	f.ackMu.Lock()
	defer f.ackMu.Unlock()
	if cur := f.acked[sessionID]; sequence > cur {
		f.acked[sessionID] = sequence
	}
}

// resetAck sets the per-session ack watermark to the number the control plane
// reports as its latest, which may be lower than the one recorded.
func (f *EventForwarder) resetAck(sessionID string, sequence uint64) {
	f.ackMu.Lock()
	defer f.ackMu.Unlock()
	f.acked[sessionID] = sequence
}

// lastAcked returns the recorded watermark for the session.
func (f *EventForwarder) lastAcked(sessionID string) uint64 {
	f.ackMu.Lock()
	defer f.ackMu.Unlock()
	return f.acked[sessionID]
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
	// settled is closed once the forwarder is done with the event.
	settled chan struct{}
	// sentAs is the number the event was last sent under. An "ok" counts for
	// the oldest event of a session on the stream only when it names this
	// number. Without StartAfter it is the session's ack'd number + 1.
	sentAs uint64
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
