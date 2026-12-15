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

//go:build quicbaas_amqp

// Package subprotocol provides WebSocket subprotocol handlers.
package subprotocol

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"

	ws "github.com/jeremyhahn/go-quicbaas/pkg/api/websocket"
)

// AMQP frame types per AMQP 0-9-1 specification.
const (
	FrameMethod    byte = 1
	FrameHeader    byte = 2
	FrameBody      byte = 3
	FrameHeartbeat byte = 8
)

// AMQP protocol constants per AMQP 0-9-1 specification.
const (
	FrameMinSize uint32 = 4096
	FrameEnd     byte   = 0xCE // 206
)

// AMQP class IDs per AMQP 0-9-1 specification.
const (
	ClassConnection uint16 = 10
	ClassChannel    uint16 = 20
	ClassExchange   uint16 = 40
	ClassQueue      uint16 = 50
	ClassBasic      uint16 = 60
	ClassTx         uint16 = 90
)

// Connection class method IDs per AMQP 0-9-1 specification.
const (
	MethodConnectionStart    uint16 = 10
	MethodConnectionStartOk  uint16 = 11
	MethodConnectionSecure   uint16 = 20
	MethodConnectionSecureOk uint16 = 21
	MethodConnectionTune     uint16 = 30
	MethodConnectionTuneOk   uint16 = 31
	MethodConnectionOpen     uint16 = 40
	MethodConnectionOpenOk   uint16 = 41
	MethodConnectionClose    uint16 = 50
	MethodConnectionCloseOk  uint16 = 51
)

// Channel class method IDs per AMQP 0-9-1 specification.
const (
	MethodChannelOpen    uint16 = 10
	MethodChannelOpenOk  uint16 = 11
	MethodChannelFlow    uint16 = 20
	MethodChannelFlowOk  uint16 = 21
	MethodChannelClose   uint16 = 40
	MethodChannelCloseOk uint16 = 41
)

// Exchange class method IDs per AMQP 0-9-1 specification.
const (
	MethodExchangeDeclare   uint16 = 10
	MethodExchangeDeclareOk uint16 = 11
	MethodExchangeDelete    uint16 = 20
	MethodExchangeDeleteOk  uint16 = 21
)

// Queue class method IDs per AMQP 0-9-1 specification.
const (
	MethodQueueDeclare   uint16 = 10
	MethodQueueDeclareOk uint16 = 11
	MethodQueueBind      uint16 = 20
	MethodQueueBindOk    uint16 = 21
	MethodQueuePurge     uint16 = 30
	MethodQueuePurgeOk   uint16 = 31
	MethodQueueDelete    uint16 = 40
	MethodQueueDeleteOk  uint16 = 41
	MethodQueueUnbind    uint16 = 50
	MethodQueueUnbindOk  uint16 = 51
)

// Basic class method IDs per AMQP 0-9-1 specification.
const (
	MethodBasicQos          uint16 = 10
	MethodBasicQosOk        uint16 = 11
	MethodBasicConsume      uint16 = 20
	MethodBasicConsumeOk    uint16 = 21
	MethodBasicCancel       uint16 = 30
	MethodBasicCancelOk     uint16 = 31
	MethodBasicPublish      uint16 = 40
	MethodBasicReturn       uint16 = 50
	MethodBasicDeliver      uint16 = 60
	MethodBasicGet          uint16 = 70
	MethodBasicGetOk        uint16 = 71
	MethodBasicGetEmpty     uint16 = 72
	MethodBasicAck          uint16 = 80
	MethodBasicReject       uint16 = 90
	MethodBasicRecoverAsync uint16 = 100
	MethodBasicRecover      uint16 = 110
	MethodBasicRecoverOk    uint16 = 111
)

// Tx class method IDs per AMQP 0-9-1 specification.
const (
	MethodTxSelect     uint16 = 10
	MethodTxSelectOk   uint16 = 11
	MethodTxCommit     uint16 = 20
	MethodTxCommitOk   uint16 = 21
	MethodTxRollback   uint16 = 30
	MethodTxRollbackOk uint16 = 31
)

// Basic content property flags per AMQP 0-9-1 specification.
const (
	BasicPropertyContentType     uint16 = 0x8000
	BasicPropertyContentEncoding uint16 = 0x4000
	BasicPropertyHeaders         uint16 = 0x2000
	BasicPropertyDeliveryMode    uint16 = 0x1000
	BasicPropertyPriority        uint16 = 0x0800
	BasicPropertyCorrelationID   uint16 = 0x0400
	BasicPropertyReplyTo         uint16 = 0x0200
	BasicPropertyExpiration      uint16 = 0x0100
	BasicPropertyMessageID       uint16 = 0x0080
	BasicPropertyTimestamp       uint16 = 0x0040
	BasicPropertyType            uint16 = 0x0020
	BasicPropertyUserID          uint16 = 0x0010
	BasicPropertyAppID           uint16 = 0x0008
	BasicPropertyReserved        uint16 = 0x0004
)

// AMQP reply codes per AMQP 0-9-1 specification.
const (
	ReplySuccess       uint16 = 200
	ContentTooLarge    uint16 = 311
	NoConsumers        uint16 = 313
	ConnectionForced   uint16 = 320
	InvalidPath        uint16 = 402
	AccessRefused      uint16 = 403
	NotFound           uint16 = 404
	ResourceLocked     uint16 = 405
	PreconditionFailed uint16 = 406
	FrameError         uint16 = 501
	SyntaxError        uint16 = 502
	CommandInvalid     uint16 = 503
	ChannelError       uint16 = 504
	UnexpectedFrame    uint16 = 505
	ResourceError      uint16 = 506
	NotAllowed         uint16 = 530
	NotImplemented     uint16 = 540
	InternalError      uint16 = 541
)

// AMQPFrame represents an AMQP 0-9-1 frame.
type AMQPFrame struct {
	Type    byte
	Channel uint16
	Payload []byte
}

// AMQPMethod represents an AMQP method frame payload.
type AMQPMethod struct {
	ClassID  uint16
	MethodID uint16
	Args     []byte
}

// BasicProperties represents AMQP Basic content properties.
type BasicProperties struct {
	ContentType     string
	ContentEncoding string
	Headers         map[string]interface{}
	DeliveryMode    uint8
	Priority        uint8
	CorrelationID   string
	ReplyTo         string
	Expiration      string
	MessageID       string
	Timestamp       uint64
	Type            string
	UserID          string
	AppID           string
}

// AMQPHandler implements the "amqp" subprotocol for AMQP 0-9-1 over WebSocket.
type AMQPHandler struct {
	// hub manages exchange/queue-based pub/sub.
	hub PubSubHub

	// messagesReceived tracks the total number of messages received.
	messagesReceived atomic.Uint64

	// messagesSent tracks the total number of messages sent.
	messagesSent atomic.Uint64

	// clientsMu protects the clients map.
	clientsMu sync.RWMutex

	// clients maps session IDs to AMQP client state.
	clients map[string]*amqpClientState

	// routesMu protects exchangeTypes and routes.
	routesMu sync.RWMutex

	// exchangeTypes maps declared exchange names to their type. The handler
	// serves one tenant, so this registry is tenant-wide, as a broker's is.
	exchangeTypes map[string]string

	// routes maps exchange names to the queue bindings made on them.
	routes map[string][]amqpRoute

	// declareMu serializes creating and deleting registry queues together
	// with the broker client's hub subscription for them, so a queue is
	// never visible before it receives publications.
	declareMu sync.Mutex

	// queuesMu protects queues and every queue's messages, bindings,
	// consumers and next. A connection's state.mu may be held while taking it, never the
	// reverse; routesMu is never held with it, and the hub is never called
	// under it.
	queuesMu sync.Mutex

	// queues is the tenant-wide queue registry. Publications reach it
	// through the broker hub client (amqpBrokerClientID).
	queues map[string]*amqpQueueState

	// brokerRegistered is set once the broker client is registered with
	// the hub.
	brokerRegistered atomic.Bool
}

// amqpBrokerClientID is the hub client through which publications to a
// declared queue reach the handler's queue registry. Hub client IDs are
// namespaced by protocol ("amqp:", "mqtt:"), so no client-supplied ID, such
// as an MQTT client identifier, can collide with the broker.
const amqpBrokerClientID = "amqp:queues"

// amqpRoute is one Queue.Bind: messages published to the exchange with a
// matching routing key go to queue.
type amqpRoute struct {
	queue      string
	bindingKey string
}

// amqpClientState holds the state for an AMQP client connection.
type amqpClientState struct {
	connected bool
	vhost     string
	channels  map[uint16]*amqpChannelState
	consumers map[amqpConsumerKey]amqpConsumer // (channel, consumerTag) -> consumer
	// deliveries carries the queue messages handed to this connection's
	// consumers to its delivery goroutine; nil when there is none.
	deliveries chan<- amqpDelivery
	// frameMax is the negotiated frame-max; 0 until Tune-Ok, which means
	// amqpDefaultFrameMax.
	frameMax uint32
	// activations are the consumer activations queued by the frames being
	// handled. The read loop runs them after writing the reply that
	// carries their Consume-Ok, so no delivery precedes it. Only the read
	// loop touches it.
	activations []func()
	mu          sync.RWMutex
}

// activateConsumers runs and clears the consumer activations queued on
// state. Call it only after the reply to the handled frames is written.
func (h *AMQPHandler) activateConsumers(state *amqpClientState) {
	activations := state.activations
	state.activations = nil
	for _, activate := range activations {
		activate()
	}
}

// amqpChannelState holds the state for an AMQP channel.
type amqpChannelState struct {
	open            bool
	flowActive      bool
	transacted      bool
	queues          map[string]*amqpQueueState
	exchanges       map[string]*amqpExchangeState
	prefetchSize    uint32
	prefetchCount   uint16
	prefetchGlobal  bool
	unackedMessages map[uint64]*amqpUnackedMessage
	nextDeliveryTag uint64
	// pending is the Basic.Publish whose content header and body frames
	// are still arriving; nil when none is.
	pending *amqpPendingPublish
	// txPublishes are the complete publications held on a transacted
	// channel until Tx.Commit; Tx.Rollback and channel close discard
	// them. Guarded by state.mu.
	txPublishes []amqpPendingPublish
	// lastQueue is the name of the queue last declared on the channel; an
	// empty queue field in a later method means it. Guarded by state.mu.
	lastQueue string
}

// amqpPendingPublish accumulates one publication's content: Basic.Publish
// opens it, the content header declares the body size, and body frames
// append until that size is reached.
type amqpPendingPublish struct {
	exchange   string
	routingKey string
	headerSeen bool
	bodySize   uint64
	body       []byte
}

// amqpMaxBodySize bounds the body size a content header may declare. It
// matches the WebSocket server's default message size limit.
const amqpMaxBodySize = 1024 * 1024

// amqpDefaultFrameMax is the frame-max Connection.Tune offers. A client may
// lower it in Tune-Ok, down to amqpMinFrameMax.
const amqpDefaultFrameMax uint32 = 131072

// amqpMinFrameMax is the smallest frame-max AMQP 0-9-1 lets a peer negotiate.
const amqpMinFrameMax uint32 = 4096

// amqpFrameOverhead is the bytes a frame adds around its payload: the
// 7-byte header and the frame-end octet.
const amqpFrameOverhead = 8

// amqpQueueState holds the state for an AMQP queue.
type amqpQueueState struct {
	name       string
	durable    bool
	exclusive  bool
	autoDelete bool
	// owner is the declaring session ID for an exclusive queue, empty
	// otherwise. It is set once at creation and never changed.
	owner    string
	messages [][]byte
	bindings []amqpBinding
	// consumers are the queue's consumers across connections; each
	// message goes to one of them, round-robin from next.
	consumers []amqpQueueConsumer
	next      int
	// hadConsumer is set once the queue gets its first consumer; an
	// auto-delete queue is deleted only after that. Guarded by queuesMu.
	hadConsumer bool
	// deleted is set when the queue leaves the registry; a channel's
	// reference to it is then stale. Guarded by queuesMu.
	deleted bool
}

// amqpQueueConsumer is one consumer of a registry queue.
type amqpQueueConsumer struct {
	sessionID   string
	consumerTag string
	channel     uint16
	// deliveries is the consumer connection's delivery channel; a consumer
	// with a nil one is never sent to.
	deliveries chan<- amqpDelivery
}

// amqpExchangeState holds the state for an AMQP exchange.
type amqpExchangeState struct {
	name    string
	typ     string
	durable bool
}

// amqpBinding represents a queue-to-exchange binding.
type amqpBinding struct {
	exchange   string
	routingKey string
}

// amqpUnackedMessage represents an unacknowledged message.
type amqpUnackedMessage struct {
	deliveryTag uint64
	queue       string
	// payload is kept until Basic.Ack, so that a failed write or a closed
	// channel or connection can give the message back to its queue.
	payload []byte
}

// amqpConsumer represents a message consumer.
type amqpConsumer struct {
	queueName   string
	consumerTag string
	channel     uint16
	noLocal     bool
	noAck       bool
	exclusive   bool
}

// ErrAMQPDisconnect indicates a clean AMQP disconnect.
var ErrAMQPDisconnect = errors.New("amqp: client disconnected")

// ErrAMQPProtocolError represents an AMQP protocol violation.
type ErrAMQPProtocolError struct {
	Message string
}

func (e *ErrAMQPProtocolError) Error() string {
	return "amqp protocol error: " + e.Message
}

// ErrAMQPChannelError represents an AMQP channel error.
type ErrAMQPChannelError struct {
	ReplyCode uint16
	ReplyText string
	ClassID   uint16
	MethodID  uint16
}

func (e *ErrAMQPChannelError) Error() string {
	return "amqp channel error: " + e.ReplyText
}

// ErrAMQPConnectionError represents an AMQP connection error.
type ErrAMQPConnectionError struct {
	ReplyCode uint16
	ReplyText string
	ClassID   uint16
	MethodID  uint16
}

func (e *ErrAMQPConnectionError) Error() string {
	return "amqp connection error: " + e.ReplyText
}

// NewAMQPHandler creates a new AMQP subprotocol handler.
// If hub is nil, an in-memory pub/sub hub is created.
func NewAMQPHandler(hub PubSubHub) *AMQPHandler {
	if hub == nil {
		hub = NewInMemoryPubSubHub()
	}
	h := &AMQPHandler{
		hub:           hub,
		clients:       make(map[string]*amqpClientState),
		exchangeTypes: make(map[string]string),
		routes:        make(map[string][]amqpRoute),
		queues:        make(map[string]*amqpQueueState),
	}
	// A failure here is retried on the first queue declaration.
	h.registerBroker()
	return h
}

// registerBroker registers the broker hub client, whose callback stores or
// dispatches publications to declared queues, unless it already is.
func (h *AMQPHandler) registerBroker() {
	if h.brokerRegistered.Load() {
		return
	}
	err := h.hub.RegisterClient(amqpBrokerClientID, func(topic string, payload []byte, _ byte, _ bool) {
		h.enqueue(topic, payload)
	})
	if err == nil {
		h.brokerRegistered.Store(true)
	}
}

// errAMQPQueueLocked reports an operation on a queue that is exclusive to
// another connection.
var errAMQPQueueLocked = errors.New("amqp: queue is exclusive to another connection")

// lockedFor reports whether the queue is exclusive to a connection other
// than sessionID's. exclusive and owner never change after creation, so
// it needs no lock.
func (q *amqpQueueState) lockedFor(sessionID string) bool {
	return q.exclusive && q.owner != sessionID
}

// queueLocked builds the RESOURCE_LOCKED Channel.Close answering an
// operation on a queue that is exclusive to another connection.
func (h *AMQPHandler) queueLocked(channel uint16, name string, classID, methodID uint16) []byte {
	return h.buildChannelClose(channel, ResourceLocked, "RESOURCE_LOCKED - queue '"+name+"' is exclusive to another connection", classID, methodID)
}

// declareQueue returns the registry queue name, creating it and
// subscribing the broker client to it when it does not exist. A new
// exclusive queue belongs to sessionID; an existing queue exclusive to
// another session returns errAMQPQueueLocked.
//
// Queue.Declare passes validate true, which checks the flags against an
// existing queue; Basic.Consume passes false and only looks it up.
func (h *AMQPHandler) declareQueue(sessionID, name string, durable, exclusive, autoDelete, validate bool) (*amqpQueueState, error) {
	h.declareMu.Lock()
	defer h.declareMu.Unlock()

	h.queuesMu.Lock()
	queue := h.queues[name]
	h.queuesMu.Unlock()
	if queue != nil {
		if queue.lockedFor(sessionID) {
			return nil, errAMQPQueueLocked
		}
		if validate {
			// durable, exclusive and autoDelete are set once at creation
			// under declareMu, which is held here.
			switch {
			case durable != queue.durable:
				return nil, &amqpInequivalentArgError{arg: "durable", received: durable, current: queue.durable}
			case exclusive != queue.exclusive:
				return nil, &amqpInequivalentArgError{arg: "exclusive", received: exclusive, current: queue.exclusive}
			case autoDelete != queue.autoDelete:
				return nil, &amqpInequivalentArgError{arg: "auto_delete", received: autoDelete, current: queue.autoDelete}
			}
		}
		return queue, nil
	}

	queue = &amqpQueueState{
		name:       name,
		durable:    durable,
		exclusive:  exclusive,
		autoDelete: autoDelete,
		messages:   make([][]byte, 0),
		bindings:   make([]amqpBinding, 0),
	}
	if exclusive {
		queue.owner = sessionID
	}
	h.queuesMu.Lock()
	h.queues[name] = queue
	h.queuesMu.Unlock()

	h.registerBroker()
	if err := h.hub.Subscribe(amqpBrokerClientID, name, 0); err != nil {
		h.queuesMu.Lock()
		delete(h.queues, name)
		h.queuesMu.Unlock()
		return nil, err
	}
	return queue, nil
}

// amqpInequivalentArgError is a Queue.Declare whose durable, exclusive or
// auto_delete flag differs from the existing queue's.
type amqpInequivalentArgError struct {
	arg               string
	received, current bool
}

// amqpConsumerKey is a consumer's identity on a connection: AMQP consumer
// tags are scoped to a channel.
type amqpConsumerKey struct {
	channel uint16
	tag     string
}

func (e *amqpInequivalentArgError) Error() string {
	return "inequivalent arg '" + e.arg + "': received '" + strconv.FormatBool(e.received) +
		"' but current is '" + strconv.FormatBool(e.current) + "'"
}

// deleteQueue removes name from the registry and unsubscribes the broker
// client from it. It returns the number of messages the queue held.
func (h *AMQPHandler) deleteQueue(name string) (uint32, bool, error) {
	return h.deleteQueueIf(name, nil)
}

// deleteQueueIf is deleteQueue for a queue cond, called under queuesMu,
// accepts; a nil cond accepts every queue. A queue cond refuses is kept,
// and deleteQueueIf returns 0, false, nil.
func (h *AMQPHandler) deleteQueueIf(name string, cond func(*amqpQueueState) bool) (uint32, bool, error) {
	h.declareMu.Lock()
	defer h.declareMu.Unlock()

	h.queuesMu.Lock()
	queue := h.queues[name]
	var count uint32
	if queue != nil && cond != nil && !cond(queue) {
		queue = nil
	}
	if queue != nil {
		count = uint32(len(queue.messages))
		delete(h.queues, name)
		queue.deleted = true
	}
	h.queuesMu.Unlock()
	if queue == nil {
		return 0, false, nil
	}
	return count, true, h.hub.Unsubscribe(amqpBrokerClientID, name)
}

// channelQueueLocked returns the queue name means on ch: the live registry
// queue, else ch's own reference unless that queue was deleted. It
// refreshes or drops ch's reference to match. The caller holds state.mu
// and h.queuesMu.
func (h *AMQPHandler) channelQueueLocked(ch *amqpChannelState, name string) *amqpQueueState {
	if q := h.queues[name]; q != nil {
		if _, ok := ch.queues[name]; ok {
			ch.queues[name] = q
		}
		return q
	}
	if q := ch.queues[name]; q != nil && !q.deleted {
		return q
	}
	delete(ch.queues, name)
	return nil
}

// queueNameOrLast returns name, or the channel's last declared queue when
// name is empty. It returns name unchanged when name is non-empty, the
// channel is not open, or no queue was declared on it. It takes state.mu.
func (h *AMQPHandler) queueNameOrLast(state *amqpClientState, channel uint16, name string) string {
	if name != "" {
		return name
	}
	state.mu.RLock()
	defer state.mu.RUnlock()
	if ch := state.channels[channel]; ch != nil && ch.lastQueue != "" {
		return ch.lastQueue
	}
	return name
}

// lookupQueue returns the registry queue name, or nil.
func (h *AMQPHandler) lookupQueue(name string) *amqpQueueState {
	h.queuesMu.Lock()
	defer h.queuesMu.Unlock()
	return h.queues[name]
}

// enqueue is the broker client's hub callback. It hands a publication for
// a declared queue to the queue's next consumer that can take it without
// blocking, or stores it. A publication for an unknown queue is dropped.
func (h *AMQPHandler) enqueue(queueName string, payload []byte) {
	message := append([]byte{}, payload...)
	h.queuesMu.Lock()
	defer h.queuesMu.Unlock()
	queue := h.queues[queueName]
	if queue == nil {
		return
	}
	// Only an empty queue hands a message straight to a consumer: stored
	// messages go first, so a new one joins the back of the queue.
	if len(queue.messages) == 0 && queue.dispatchLocked(message) {
		return
	}
	queue.messages = append(queue.messages, message)
	queue.drainLocked()
}

// drainLocked hands stored messages, from the front, to consumers until
// none has room. The caller holds h.queuesMu.
func (q *amqpQueueState) drainLocked() {
	for len(q.messages) > 0 && q.dispatchLocked(q.messages[0]) {
		q.messages = q.messages[1:]
	}
}

// drainFor resumes every queue that has stored messages and a consumer
// delivering on deliveries. The delivery goroutine calls it whenever it has
// taken a delivery off its buffer, so a backlog larger than the buffer
// keeps flowing, in queue order, as capacity frees up.
func (h *AMQPHandler) drainFor(deliveries chan<- amqpDelivery) {
	h.queuesMu.Lock()
	defer h.queuesMu.Unlock()
	for _, queue := range h.queues {
		if len(queue.messages) == 0 {
			continue
		}
		for _, c := range queue.consumers {
			if c.deliveries == deliveries {
				queue.drainLocked()
				break
			}
		}
	}
}

// dispatchLocked hands payload to the next consumer, round-robin, whose
// delivery channel has room. It reports whether one took it. The caller
// holds h.queuesMu.
func (q *amqpQueueState) dispatchLocked(payload []byte) bool {
	n := len(q.consumers)
	for i := range n {
		idx := (q.next + i) % n
		c := q.consumers[idx]
		if c.deliveries == nil {
			continue
		}
		select {
		case c.deliveries <- amqpDelivery{queue: q.name, channel: c.channel, consumerTag: c.consumerTag, payload: payload}:
			q.next = (idx + 1) % n
			return true
		default:
		}
	}
	return false
}

// drainQueue hands stored messages of queueName to its consumers until
// none can take the next one without blocking.
func (h *AMQPHandler) drainQueue(queueName string) {
	h.queuesMu.Lock()
	defer h.queuesMu.Unlock()
	queue := h.queues[queueName]
	if queue == nil {
		return
	}
	queue.drainLocked()
}

// requeue puts payload back at the front of queueName and offers the
// queue's messages to its consumers again.
func (h *AMQPHandler) requeue(queueName string, payload []byte) {
	h.queuesMu.Lock()
	queue := h.queues[queueName]
	if queue != nil {
		queue.messages = append([][]byte{payload}, queue.messages...)
	}
	h.queuesMu.Unlock()
	if queue != nil {
		h.drainQueue(queueName)
	}
}

// addQueueConsumer adds consumer to the registry queue queueName,
// replacing one with the same session, channel and tag.
func (h *AMQPHandler) addQueueConsumer(queueName string, consumer amqpQueueConsumer) {
	h.queuesMu.Lock()
	defer h.queuesMu.Unlock()
	queue := h.queues[queueName]
	if queue == nil {
		return
	}
	queue.hadConsumer = true
	for i, c := range queue.consumers {
		if c.sessionID == consumer.sessionID && c.channel == consumer.channel && c.consumerTag == consumer.consumerTag {
			queue.consumers[i] = consumer
			return
		}
	}
	queue.consumers = append(queue.consumers, consumer)
}

// removeQueueConsumer removes the consumer sessionID/channel/consumerTag
// from the registry queue queueName.
func (h *AMQPHandler) removeQueueConsumer(queueName, sessionID string, channel uint16, consumerTag string) {
	h.queuesMu.Lock()
	defer h.queuesMu.Unlock()
	if queue := h.queues[queueName]; queue != nil {
		queue.removeConsumersLocked(func(c amqpQueueConsumer) bool {
			return c.sessionID == sessionID && c.channel == channel && c.consumerTag == consumerTag
		})
	}
}

// removeSessionConsumers removes every consumer of sessionID from the
// registry. It returns the names of the queues it removed at least one
// consumer from.
func (h *AMQPHandler) removeSessionConsumers(sessionID string) []string {
	h.queuesMu.Lock()
	defer h.queuesMu.Unlock()
	var names []string
	for name, queue := range h.queues {
		before := len(queue.consumers)
		queue.removeConsumersLocked(func(c amqpQueueConsumer) bool {
			return c.sessionID == sessionID
		})
		if len(queue.consumers) < before {
			names = append(names, name)
		}
	}
	return names
}

// autoDeleteQueue deletes name, its routes and its broker subscription
// when it is an auto-delete queue that has had a consumer and has none
// left. Call it with no lock held.
func (h *AMQPHandler) autoDeleteQueue(name string) {
	// A hub error is ignored, as in deleteExclusiveQueues.
	if _, deleted, _ := h.deleteQueueIf(name, func(q *amqpQueueState) bool {
		return q.autoDelete && q.hadConsumer && len(q.consumers) == 0
	}); deleted {
		h.removeQueueRoutes(name)
	}
}

// removeConsumersLocked removes the consumers match selects, keeping the
// round-robin position on the consumer that was next. The caller holds
// h.queuesMu.
func (q *amqpQueueState) removeConsumersLocked(match func(amqpQueueConsumer) bool) {
	kept := q.consumers[:0]
	next := 0
	for i, c := range q.consumers {
		if match(c) {
			continue
		}
		if i < q.next {
			next++
		}
		kept = append(kept, c)
	}
	clear(q.consumers[len(kept):])
	q.consumers = kept
	q.next = next
	if q.next >= len(q.consumers) {
		q.next = 0
	}
}

// Name returns the subprotocol name.
func (h *AMQPHandler) Name() string {
	return "amqp"
}

// HandleConnection handles a WebSocket connection using the AMQP 0-9-1 protocol.
func (h *AMQPHandler) HandleConnection(ctx context.Context, conn *websocket.Conn, session *ws.Session) error {
	clientState := &amqpClientState{
		channels:  make(map[uint16]*amqpChannelState),
		consumers: make(map[amqpConsumerKey]amqpConsumer),
	}

	// Message delivery channel for this client. The queue registry sends
	// on it without blocking while holding h.queuesMu, so a send may race
	// the connection going away: never close it. cancelDelivery stops the
	// delivery goroutine.
	deliveryChan := make(chan amqpDelivery, 100)
	clientState.deliveries = deliveryChan

	// The delivery goroutine closes deliveryDone when it returns.
	deliveryCtx, cancelDelivery := context.WithCancel(ctx)
	deliveryDone := make(chan struct{})

	// Register cleanup on connection close
	defer func() {
		h.clientsMu.Lock()
		delete(h.clients, session.ID)
		h.clientsMu.Unlock()

		// Stop the delivery goroutine and wait for it, so nothing more is
		// written or recorded as unacknowledged.
		cancelDelivery()
		<-deliveryDone

		// Stop dispatching to this connection, then take back what it
		// holds: per queue, the unacknowledged deliveries in tag order,
		// then the ones it was handed but never sent, then what was stored.
		consumed := h.removeSessionConsumers(session.ID)
		clientState.mu.Lock()
		channelNumbers := make([]uint16, 0, len(clientState.channels))
		for n := range clientState.channels {
			channelNumbers = append(channelNumbers, n)
		}
		slices.Sort(channelNumbers)
		var unacked []amqpUnackedMessage
		for _, n := range channelNumbers {
			unacked = append(unacked, takeUnackedLocked(clientState.channels[n])...)
		}
		clientState.mu.Unlock()

		var undelivered []amqpDelivery
	drain:
		for {
			select {
			case d := <-deliveryChan:
				undelivered = append(undelivered, d)
			default:
				break drain
			}
		}
		for i := len(undelivered) - 1; i >= 0; i-- {
			h.requeue(undelivered[i].queue, undelivered[i].payload)
		}
		h.requeueUnacked(unacked)
		h.deleteExclusiveQueues(session.ID)
		for _, name := range consumed {
			h.autoDeleteQueue(name)
		}
	}()

	// Store client state
	h.clientsMu.Lock()
	h.clients[session.ID] = clientState
	h.clientsMu.Unlock()

	// Start message delivery goroutine
	go func() {
		defer close(deliveryDone)
		h.deliverMessages(deliveryCtx, conn, clientState, deliveryChan)
	}()

	// Read protocol header first
	_, headerData, err := conn.Read(ctx)
	if err != nil {
		if ctx.Err() != nil || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return nil
		}
		return err
	}

	h.messagesReceived.Add(1)
	session.UpdateActivity()

	// Validate AMQP protocol header
	if !h.validateProtocolHeader(headerData) {
		// Send protocol header response
		response := h.buildProtocolHeader()
		if err := conn.Write(ctx, websocket.MessageBinary, response); err != nil {
			return err
		}
		h.messagesSent.Add(1)
		return &ErrAMQPProtocolError{Message: "invalid protocol header"}
	}

	// Send Connection.Start
	startFrame := h.buildConnectionStart()
	if err := conn.Write(ctx, websocket.MessageBinary, startFrame); err != nil {
		return err
	}
	h.messagesSent.Add(1)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		// Read WebSocket message
		_, data, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
				return nil
			}
			return err
		}

		h.messagesReceived.Add(1)
		session.UpdateActivity()

		// Parse and handle AMQP frame
		response, err := h.handleFrame(ctx, data, session, clientState)
		if err != nil {
			if errors.Is(err, ErrAMQPDisconnect) {
				return nil
			}
			return err
		}

		// Send response if any
		if response != nil {
			if err := conn.Write(ctx, websocket.MessageBinary, response); err != nil {
				return err
			}
			h.messagesSent.Add(1)
		}
		// Consumers start receiving only now that their Consume-Ok is
		// written (at once for no-wait).
		h.activateConsumers(clientState)
	}
}

// amqpDelivery represents a message to be delivered to a client.
type amqpDelivery struct {
	queue       string
	channel     uint16
	consumerTag string
	payload     []byte
}

// deliverMessages handles outbound message delivery to the client.
func (h *AMQPHandler) deliverMessages(ctx context.Context, conn *websocket.Conn, state *amqpClientState, deliveryChan <-chan amqpDelivery) {
	for {
		select {
		case <-ctx.Done():
			return
		case delivery := <-deliveryChan:

			state.mu.Lock()
			consumer, found := state.consumers[amqpConsumerKey{channel: delivery.channel, tag: delivery.consumerTag}]
			var ch *amqpChannelState
			if found {
				ch = state.channels[consumer.channel]
			}
			if !found || consumer.queueName != delivery.queue || ch == nil {
				state.mu.Unlock()
				// The consumer was cancelled, or its channel closed, after
				// the registry handed it this message: give the message
				// back to the queue.
				h.requeue(delivery.queue, delivery.payload)
				h.drainFor(state.deliveries)
				continue
			}
			// Delivery tags are per channel. Until Basic.Ack the channel
			// keeps the message, so it can be requeued.
			ch.nextDeliveryTag++
			tag := ch.nextDeliveryTag
			if !consumer.noAck {
				ch.unackedMessages[tag] = &amqpUnackedMessage{deliveryTag: tag, queue: delivery.queue, payload: delivery.payload}
			}
			frameMax := state.frameMax
			state.mu.Unlock()

			// Build Basic.Deliver frame
			deliverFrame := h.buildBasicDeliver(consumer.channel, consumer.consumerTag, tag, delivery.queue, delivery.payload, frameMax)

			if err := conn.Write(ctx, websocket.MessageBinary, deliverFrame); err != nil {
				// The message did not reach the client: give it back,
				// unless a channel close has already taken it.
				giveBack := consumer.noAck
				if !consumer.noAck {
					state.mu.Lock()
					if _, ok := ch.unackedMessages[tag]; ok {
						delete(ch.unackedMessages, tag)
						giveBack = true
					}
					state.mu.Unlock()
				}
				if giveBack {
					h.requeue(delivery.queue, delivery.payload)
				}
				return
			}
			h.messagesSent.Add(1)
			// The buffer has room again: resume queues holding a backlog.
			h.drainFor(state.deliveries)
		}
	}
}

// takeUnackedLocked removes and returns a channel's unacknowledged
// deliveries in delivery-tag order. The caller holds state.mu.
func takeUnackedLocked(ch *amqpChannelState) []amqpUnackedMessage {
	tags := make([]uint64, 0, len(ch.unackedMessages))
	for tag := range ch.unackedMessages {
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	items := make([]amqpUnackedMessage, 0, len(tags))
	for _, tag := range tags {
		items = append(items, *ch.unackedMessages[tag])
		delete(ch.unackedMessages, tag)
	}
	return items
}

// requeueUnacked gives unacknowledged deliveries back to their queues. It
// requeues them in reverse, so each queue gets them back at its front in
// delivery-tag order. The caller must not hold state.mu or h.queuesMu.
func (h *AMQPHandler) requeueUnacked(items []amqpUnackedMessage) {
	for i := len(items) - 1; i >= 0; i-- {
		h.requeue(items[i].queue, items[i].payload)
	}
}

// validateProtocolHeader checks if the data is a valid AMQP 0-9-1 protocol header.
// AMQP 0-9-1 header format: 'A' 'M' 'Q' 'P' 0x00 major minor revision
// For AMQP 0-9-1: 'A' 'M' 'Q' 'P' 0x00 0x00 0x09 0x01.
func (h *AMQPHandler) validateProtocolHeader(data []byte) bool {
	expected := []byte{'A', 'M', 'Q', 'P', 0x00, 0x00, 0x09, 0x01}
	if len(data) < 8 {
		return false
	}
	return bytes.Equal(data[:8], expected)
}

// buildProtocolHeader builds an AMQP 0-9-1 protocol header.
// Format: 'A' 'M' 'Q' 'P' 0x00 major minor revision.
func (h *AMQPHandler) buildProtocolHeader() []byte {
	return []byte{'A', 'M', 'Q', 'P', 0x00, 0x00, 0x09, 0x01}
}

// buildConnectionStart builds a Connection.Start method frame.
func (h *AMQPHandler) buildConnectionStart() []byte {
	// Build method arguments
	args := &bytes.Buffer{}
	// Version major (octet)
	args.WriteByte(0)
	// Version minor (octet)
	args.WriteByte(9)
	// Server properties (table)
	writeTable(args, map[string]interface{}{
		"product":     "go-quicbaas",
		"version":     "1.0.0",
		"platform":    "Go",
		"information": "https://github.com/jeremyhahn/go-quicbaas",
	})
	// Mechanisms (longstring)
	mechanisms := "PLAIN"
	writeLongString(args, mechanisms)
	// Locales (longstring)
	locales := "en_US"
	writeLongString(args, locales)

	return h.buildMethodFrame(0, ClassConnection, MethodConnectionStart, args.Bytes())
}

// buildMethodFrame builds an AMQP method frame.
func (h *AMQPHandler) buildMethodFrame(channel uint16, classID, methodID uint16, args []byte) []byte {
	// Method frame payload: class-id (2) + method-id (2) + args
	// Writes to a bytes.Buffer never fail.
	payload := &bytes.Buffer{}
	_ = binary.Write(payload, binary.BigEndian, classID)
	_ = binary.Write(payload, binary.BigEndian, methodID)
	payload.Write(args)

	return h.buildFrame(FrameMethod, channel, payload.Bytes())
}

// buildFrame builds an AMQP frame.
// Frame format: type (1) + channel (2) + size (4) + payload + frame-end (1).
func (h *AMQPHandler) buildFrame(frameType byte, channel uint16, payload []byte) []byte {
	buf := &bytes.Buffer{}
	buf.WriteByte(frameType)
	_ = binary.Write(buf, binary.BigEndian, channel)
	_ = binary.Write(buf, binary.BigEndian, uint32(len(payload)))
	buf.Write(payload)
	buf.WriteByte(FrameEnd)
	return buf.Bytes()
}

// handleFrame parses and handles every AMQP frame in one WebSocket message,
// in order, and returns their responses concatenated. Frames that follow a
// Channel.Close the message produced on the same channel are discarded, as
// AMQP requires until the client's Close-Ok.
func (h *AMQPHandler) handleFrame(ctx context.Context, data []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	var out []byte
	var closed map[uint16]bool
	for {
		frame, n, err := h.nextFrame(data)
		if err != nil {
			return out, err
		}
		data = data[n:]
		if !closed[frame.Channel] {
			resp, err := h.dispatchFrame(ctx, frame, session, state)
			out = append(out, resp...)
			if err != nil {
				return out, err
			}
			if isChannelClose(resp) {
				if closed == nil {
					closed = make(map[uint16]bool)
				}
				closed[frame.Channel] = true
			}
		}
		if len(data) == 0 {
			return out, nil
		}
	}
}

// isChannelClose reports whether resp starts with a Channel.Close method
// frame.
func isChannelClose(resp []byte) bool {
	return len(resp) >= 11 && resp[0] == FrameMethod &&
		binary.BigEndian.Uint16(resp[7:9]) == ClassChannel &&
		binary.BigEndian.Uint16(resp[9:11]) == MethodChannelClose
}

// dispatchFrame handles one parsed AMQP frame according to its type.
func (h *AMQPHandler) dispatchFrame(ctx context.Context, frame *AMQPFrame, session *ws.Session, state *amqpClientState) ([]byte, error) {
	switch frame.Type {
	case FrameMethod:
		return h.handleMethodFrame(ctx, frame, session, state)
	case FrameHeader:
		return h.handleContentHeader(frame, state)
	case FrameBody:
		return h.handleContentBody(frame, state)
	case FrameHeartbeat:
		return h.handleHeartbeat(frame)
	default:
		return nil, &ErrAMQPProtocolError{Message: "unknown frame type"}
	}
}

// parseFrame parses raw data into an AMQPFrame.
func (h *AMQPHandler) parseFrame(data []byte) (*AMQPFrame, error) {
	frame, _, err := h.nextFrame(data)
	return frame, err
}

// nextFrame parses the first AMQP frame in data and returns it with the
// number of bytes it occupies.
func (h *AMQPHandler) nextFrame(data []byte) (*AMQPFrame, int, error) {
	if len(data) < 8 {
		return nil, 0, &ErrAMQPProtocolError{Message: "frame too short"}
	}

	frameType := data[0]
	channel := binary.BigEndian.Uint16(data[1:3])
	size := binary.BigEndian.Uint32(data[3:7])

	// Compare before adding: 7+size+1 in uint32 wraps for sizes near the
	// maximum, which would let the indexing below run past the data.
	if uint64(size) > uint64(len(data)-8) {
		return nil, 0, &ErrAMQPProtocolError{Message: "frame payload incomplete"}
	}

	// Verify frame-end marker
	if data[7+size] != FrameEnd {
		return nil, 0, &ErrAMQPProtocolError{Message: "invalid frame-end marker"}
	}

	payload := data[7 : 7+size]

	return &AMQPFrame{
		Type:    frameType,
		Channel: channel,
		Payload: payload,
	}, int(8 + size), nil
}

// methodKey is used for method dispatch lookup.
type methodKey struct {
	classID  uint16
	methodID uint16
}

// methodHandler is a function type for handling AMQP methods.
type methodHandler func(context.Context, *AMQPFrame, []byte, *ws.Session, *amqpClientState) ([]byte, error)

// handleMethodFrame handles an AMQP method frame.
func (h *AMQPHandler) handleMethodFrame(ctx context.Context, frame *AMQPFrame, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(frame.Payload) < 4 {
		return nil, &ErrAMQPProtocolError{Message: "method frame too short"}
	}

	classID := binary.BigEndian.Uint16(frame.Payload[0:2])
	methodID := binary.BigEndian.Uint16(frame.Payload[2:4])
	args := frame.Payload[4:]

	// Method dispatch using map for O(1) lookup
	handlers := map[methodKey]methodHandler{
		// Connection class
		{ClassConnection, MethodConnectionStartOk}:  h.handleConnectionStartOk,
		{ClassConnection, MethodConnectionSecureOk}: h.handleConnectionSecureOk,
		{ClassConnection, MethodConnectionTuneOk}:   h.handleConnectionTuneOk,
		{ClassConnection, MethodConnectionOpen}:     h.handleConnectionOpen,
		{ClassConnection, MethodConnectionClose}:    h.handleConnectionClose,
		// Channel class
		{ClassChannel, MethodChannelOpen}:  h.handleChannelOpen,
		{ClassChannel, MethodChannelFlow}:  h.handleChannelFlow,
		{ClassChannel, MethodChannelClose}: h.handleChannelClose,
		// Exchange class
		{ClassExchange, MethodExchangeDeclare}: h.handleExchangeDeclare,
		{ClassExchange, MethodExchangeDelete}:  h.handleExchangeDelete,
		// Queue class
		{ClassQueue, MethodQueueDeclare}: h.handleQueueDeclare,
		{ClassQueue, MethodQueueBind}:    h.handleQueueBind,
		{ClassQueue, MethodQueueUnbind}:  h.handleQueueUnbind,
		{ClassQueue, MethodQueuePurge}:   h.handleQueuePurge,
		{ClassQueue, MethodQueueDelete}:  h.handleQueueDelete,
		// Basic class
		{ClassBasic, MethodBasicQos}:          h.handleBasicQos,
		{ClassBasic, MethodBasicConsume}:      h.handleBasicConsume,
		{ClassBasic, MethodBasicCancel}:       h.handleBasicCancel,
		{ClassBasic, MethodBasicPublish}:      h.handleBasicPublish,
		{ClassBasic, MethodBasicGet}:          h.handleBasicGet,
		{ClassBasic, MethodBasicAck}:          h.handleBasicAck,
		{ClassBasic, MethodBasicReject}:       h.handleBasicReject,
		{ClassBasic, MethodBasicRecoverAsync}: h.handleBasicRecoverAsync,
		{ClassBasic, MethodBasicRecover}:      h.handleBasicRecover,
		// Tx class
		{ClassTx, MethodTxSelect}:   h.handleTxSelect,
		{ClassTx, MethodTxCommit}:   h.handleTxCommit,
		{ClassTx, MethodTxRollback}: h.handleTxRollback,
	}

	key := methodKey{classID: classID, methodID: methodID}
	handler, ok := handlers[key]
	if !ok {
		return nil, &ErrAMQPProtocolError{Message: "unsupported method"}
	}

	return handler(ctx, frame, args, session, state)
}

// Connection class handlers

// handleConnectionStartOk handles Connection.Start-Ok.
func (h *AMQPHandler) handleConnectionStartOk(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse client properties and authentication (simplified)
	// Send Connection.Tune
	tuneArgs := &bytes.Buffer{}
	_ = binary.Write(tuneArgs, binary.BigEndian, uint16(2047))        // channel-max
	_ = binary.Write(tuneArgs, binary.BigEndian, amqpDefaultFrameMax) // frame-max
	_ = binary.Write(tuneArgs, binary.BigEndian, uint16(60))          // heartbeat

	return h.buildMethodFrame(0, ClassConnection, MethodConnectionTune, tuneArgs.Bytes()), nil
}

// handleConnectionSecureOk handles Connection.Secure-Ok (SASL challenge response).
func (h *AMQPHandler) handleConnectionSecureOk(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// SASL authentication challenge/response
	// For PLAIN mechanism, just proceed to Tune
	tuneArgs := &bytes.Buffer{}
	_ = binary.Write(tuneArgs, binary.BigEndian, uint16(2047))        // channel-max
	_ = binary.Write(tuneArgs, binary.BigEndian, amqpDefaultFrameMax) // frame-max
	_ = binary.Write(tuneArgs, binary.BigEndian, uint16(60))          // heartbeat

	return h.buildMethodFrame(0, ClassConnection, MethodConnectionTune, tuneArgs.Bytes()), nil
}

// handleConnectionTuneOk handles Connection.Tune-Ok.
func (h *AMQPHandler) handleConnectionTuneOk(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Tune-Ok: channel-max (short), frame-max (long), heartbeat (short).
	if len(args) < 6 {
		return nil, &ErrAMQPProtocolError{Message: "invalid Connection.Tune-Ok arguments"}
	}
	frameMax := binary.BigEndian.Uint32(args[2:6])
	switch {
	case frameMax == 0 || frameMax > amqpDefaultFrameMax:
		frameMax = amqpDefaultFrameMax
	case frameMax < amqpMinFrameMax:
		frameMax = amqpMinFrameMax
	}
	state.mu.Lock()
	state.frameMax = frameMax
	state.mu.Unlock()
	// Waiting for Connection.Open.
	return nil, nil
}

// handleConnectionOpen handles Connection.Open.
func (h *AMQPHandler) handleConnectionOpen(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse virtual host (shortstring)
	if len(args) < 1 {
		return nil, &ErrAMQPProtocolError{Message: "missing vhost"}
	}
	vhostLen := int(args[0])
	if len(args) < 1+vhostLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid vhost"}
	}
	vhost := string(args[1 : 1+vhostLen])
	// Skip reserved-1 (shortstring) and reserved-2 (bit)

	state.mu.Lock()
	state.vhost = vhost
	state.connected = true
	state.mu.Unlock()

	// Send Connection.Open-Ok with reserved-1 (shortstring, empty)
	openOkArgs := &bytes.Buffer{}
	writeShortString(openOkArgs, "") // reserved-1

	return h.buildMethodFrame(0, ClassConnection, MethodConnectionOpenOk, openOkArgs.Bytes()), nil
}

// handleConnectionClose handles Connection.Close.
func (h *AMQPHandler) handleConnectionClose(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse: reply-code (short), reply-text (shortstring), class-id (short), method-id (short)
	// Send Connection.Close-Ok (no fields)
	closeOk := h.buildMethodFrame(0, ClassConnection, MethodConnectionCloseOk, nil)
	return closeOk, ErrAMQPDisconnect
}

// Channel class handlers

// handleChannelOpen handles Channel.Open.
func (h *AMQPHandler) handleChannelOpen(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse reserved-1 (shortstring)
	state.mu.Lock()
	if state.channels[frame.Channel] == nil {
		state.channels[frame.Channel] = &amqpChannelState{
			open:            true,
			flowActive:      true, // channels start with flow active
			queues:          make(map[string]*amqpQueueState),
			exchanges:       make(map[string]*amqpExchangeState),
			unackedMessages: make(map[uint64]*amqpUnackedMessage),
		}
	}
	state.mu.Unlock()

	// Send Channel.Open-Ok with reserved-1 (longstring, empty)
	openOkArgs := &bytes.Buffer{}
	writeLongString(openOkArgs, "") // reserved-1

	return h.buildMethodFrame(frame.Channel, ClassChannel, MethodChannelOpenOk, openOkArgs.Bytes()), nil
}

// handleChannelFlow handles Channel.Flow.
func (h *AMQPHandler) handleChannelFlow(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse: active (bit)
	active := len(args) > 0 && (args[0]&0x01) != 0

	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		ch.flowActive = active
	}
	state.mu.Unlock()

	// Send Channel.Flow-Ok with active (bit)
	flowOkArgs := &bytes.Buffer{}
	if active {
		flowOkArgs.WriteByte(1)
	} else {
		flowOkArgs.WriteByte(0)
	}

	return h.buildMethodFrame(frame.Channel, ClassChannel, MethodChannelFlowOk, flowOkArgs.Bytes()), nil
}

// handleChannelClose handles Channel.Close.
func (h *AMQPHandler) handleChannelClose(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse: reply-code (short), reply-text (shortstring), class-id (short), method-id (short)
	state.mu.Lock()
	var unacked []amqpUnackedMessage
	if ch := state.channels[frame.Channel]; ch != nil {
		unacked = takeUnackedLocked(ch)
	}
	delete(state.channels, frame.Channel)
	// The channel's consumers go with it, so that what it gives back is
	// not dispatched to them again.
	var closed []amqpConsumer
	for key, consumer := range state.consumers {
		if consumer.channel == frame.Channel {
			closed = append(closed, consumer)
			delete(state.consumers, key)
		}
	}
	state.mu.Unlock()

	for _, consumer := range closed {
		h.removeQueueConsumer(consumer.queueName, session.ID, consumer.channel, consumer.consumerTag)
	}
	h.requeueUnacked(unacked)
	for _, consumer := range closed {
		h.autoDeleteQueue(consumer.queueName)
	}

	// Send Channel.Close-Ok (no fields)
	return h.buildMethodFrame(frame.Channel, ClassChannel, MethodChannelCloseOk, nil), nil
}

// Exchange class handlers

// handleExchangeDeclare handles Exchange.Declare.
func (h *AMQPHandler) handleExchangeDeclare(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "exchange declare args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Exchange name (shortstring)
	exchangeNameLen := int(args[offset])
	offset++
	if len(args) < offset+exchangeNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid exchange name"}
	}
	exchangeName := string(args[offset : offset+exchangeNameLen])
	offset += exchangeNameLen

	// Type (shortstring)
	if len(args) < offset+1 {
		return nil, &ErrAMQPProtocolError{Message: "missing exchange type"}
	}
	typeLen := int(args[offset])
	offset++
	if len(args) < offset+typeLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid exchange type"}
	}
	exchangeType := string(args[offset : offset+typeLen])
	offset += typeLen

	// Flags (1 byte): passive, durable, reserved-2, reserved-3, no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	passive := (flags & 0x01) != 0
	durable := (flags & 0x02) != 0
	noWait := (flags & 0x10) != 0

	// Store exchange state
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch == nil {
		state.mu.Unlock()
		return nil, &ErrAMQPProtocolError{Message: "channel not open"}
	}

	if passive {
		// Check if exchange exists
		if ch.exchanges[exchangeName] == nil {
			state.mu.Unlock()
			return h.buildChannelClose(frame.Channel, NotFound, "NOT_FOUND - no exchange '"+exchangeName+"'", ClassExchange, MethodExchangeDeclare), nil
		}
		state.mu.Unlock()
	} else {
		state.mu.Unlock()

		// The tenant-wide registry decides first, without state.mu held, so
		// an incompatible redeclaration leaves the channel and the live
		// routing untouched.
		if existing, ok := h.declareExchangeType(exchangeName, exchangeType); !ok {
			return h.buildChannelClose(frame.Channel, PreconditionFailed,
				"PRECONDITION_FAILED - inequivalent arg 'type' for exchange '"+exchangeName+"': received '"+exchangeType+"' but current is '"+existing+"'",
				ClassExchange, MethodExchangeDeclare), nil
		}

		state.mu.Lock()
		ch = state.channels[frame.Channel]
		if ch == nil {
			state.mu.Unlock()
			return nil, &ErrAMQPProtocolError{Message: "channel not open"}
		}
		ch.exchanges[exchangeName] = &amqpExchangeState{
			name:    exchangeName,
			typ:     exchangeType,
			durable: durable,
		}
		state.mu.Unlock()
	}

	// Send Exchange.Declare-Ok if not no-wait
	if noWait {
		return nil, nil
	}
	return h.buildMethodFrame(frame.Channel, ClassExchange, MethodExchangeDeclareOk, nil), nil
}

// handleExchangeDelete handles Exchange.Delete.
func (h *AMQPHandler) handleExchangeDelete(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "exchange delete args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Exchange name (shortstring)
	exchangeNameLen := int(args[offset])
	offset++
	if len(args) < offset+exchangeNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid exchange name"}
	}
	exchangeName := string(args[offset : offset+exchangeNameLen])
	offset += exchangeNameLen

	// Flags (1 byte): if-unused, no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	noWait := (flags & 0x02) != 0

	// Delete exchange
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch == nil {
		state.mu.Unlock()
		return nil, &ErrAMQPProtocolError{Message: "channel not open"}
	}
	delete(ch.exchanges, exchangeName)
	state.mu.Unlock()
	h.removeExchange(exchangeName)

	// Send Exchange.Delete-Ok if not no-wait
	if noWait {
		return nil, nil
	}
	return h.buildMethodFrame(frame.Channel, ClassExchange, MethodExchangeDeleteOk, nil), nil
}

// Queue class handlers

// handleQueueDeclare handles Queue.Declare.
func (h *AMQPHandler) handleQueueDeclare(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "queue declare args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Queue name (shortstring)
	queueNameLen := int(args[offset])
	offset++
	if len(args) < offset+queueNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid queue name"}
	}
	queueName := string(args[offset : offset+queueNameLen])
	offset += queueNameLen

	// Flags (1 byte): passive, durable, exclusive, auto-delete, no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	passive := (flags & 0x01) != 0
	durable := (flags & 0x02) != 0
	exclusive := (flags & 0x04) != 0
	autoDelete := (flags & 0x08) != 0
	noWait := (flags & 0x10) != 0

	// An empty name asks for a server-generated one; for a passive
	// declaration it means the channel's last declared queue.
	if queueName == "" {
		if passive {
			queueName = h.queueNameOrLast(state, frame.Channel, "")
		} else {
			queueName = "amq.gen-" + rand.Text()
		}
	}

	state.mu.RLock()
	channelOpen := state.channels[frame.Channel] != nil
	state.mu.RUnlock()
	if !channelOpen {
		return nil, &ErrAMQPProtocolError{Message: "channel not open"}
	}

	// The queue lives in the tenant-wide registry; the channel keeps a
	// pointer to it.
	var queue *amqpQueueState
	if !passive {
		declared, err := h.declareQueue(session.ID, queueName, durable, exclusive, autoDelete, true)
		if errors.Is(err, errAMQPQueueLocked) {
			return h.queueLocked(frame.Channel, queueName, ClassQueue, MethodQueueDeclare), nil
		}
		var ineq *amqpInequivalentArgError
		if errors.As(err, &ineq) {
			return h.buildChannelClose(frame.Channel, PreconditionFailed,
				"PRECONDITION_FAILED - inequivalent arg '"+ineq.arg+"' for queue '"+queueName+"': received '"+
					strconv.FormatBool(ineq.received)+"' but current is '"+strconv.FormatBool(ineq.current)+"'",
				ClassQueue, MethodQueueDeclare), nil
		}
		if err != nil {
			return nil, err
		}
		queue = declared
	}

	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch == nil {
		state.mu.Unlock()
		return nil, &ErrAMQPProtocolError{Message: "channel not open"}
	}
	h.queuesMu.Lock()
	if passive {
		queue = h.channelQueueLocked(ch, queueName)
		if queue == nil {
			h.queuesMu.Unlock()
			state.mu.Unlock()
			return h.buildChannelClose(frame.Channel, NotFound, "NOT_FOUND - no queue '"+queueName+"'", ClassQueue, MethodQueueDeclare), nil
		}
		if queue.lockedFor(session.ID) {
			h.queuesMu.Unlock()
			state.mu.Unlock()
			return h.queueLocked(frame.Channel, queueName, ClassQueue, MethodQueueDeclare), nil
		}
	}
	ch.queues[queueName] = queue
	ch.lastQueue = queueName
	messageCount := uint32(len(queue.messages))
	consumerCount := uint32(len(queue.consumers))
	h.queuesMu.Unlock()
	state.mu.Unlock()

	// Send Queue.Declare-Ok if not no-wait
	if noWait {
		return nil, nil
	}

	// Queue.Declare-Ok: queue (shortstring), message-count (long), consumer-count (long)
	declareOkArgs := &bytes.Buffer{}
	writeShortString(declareOkArgs, queueName)
	_ = binary.Write(declareOkArgs, binary.BigEndian, messageCount)
	_ = binary.Write(declareOkArgs, binary.BigEndian, consumerCount)

	return h.buildMethodFrame(frame.Channel, ClassQueue, MethodQueueDeclareOk, declareOkArgs.Bytes()), nil
}

// handleQueueBind handles Queue.Bind.
func (h *AMQPHandler) handleQueueBind(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "queue bind args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Queue name (shortstring)
	queueNameLen := int(args[offset])
	offset++
	if len(args) < offset+queueNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid queue name"}
	}
	queueName := []byte(h.queueNameOrLast(state, frame.Channel, string(args[offset:offset+queueNameLen])))
	offset += queueNameLen

	// Exchange name (shortstring)
	if len(args) < offset+1 {
		return nil, &ErrAMQPProtocolError{Message: "missing exchange name"}
	}
	exchangeNameLen := int(args[offset])
	offset++
	if len(args) < offset+exchangeNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid exchange name"}
	}
	exchangeName := string(args[offset : offset+exchangeNameLen])
	offset += exchangeNameLen

	// Routing key (shortstring)
	if len(args) < offset+1 {
		return nil, &ErrAMQPProtocolError{Message: "missing routing key"}
	}
	routingKeyLen := int(args[offset])
	offset++
	routingKey := ""
	if len(args) >= offset+routingKeyLen {
		routingKey = string(args[offset : offset+routingKeyLen])
		offset += routingKeyLen
	}

	// Flags (1 byte): no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	noWait := (flags & 0x01) != 0

	// Store binding. The queue is shared by every connection that declared
	// it; its bindings belong to queuesMu, not to this state.mu.
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		h.queuesMu.Lock()
		queue := h.channelQueueLocked(ch, string(queueName))
		if queue != nil && queue.lockedFor(session.ID) {
			h.queuesMu.Unlock()
			state.mu.Unlock()
			return h.queueLocked(frame.Channel, string(queueName), ClassQueue, MethodQueueBind), nil
		}
		if queue != nil {
			queue.bindings = append(queue.bindings, amqpBinding{
				exchange:   exchangeName,
				routingKey: routingKey,
			})
		}
		h.queuesMu.Unlock()
	}
	state.mu.Unlock()
	h.addRoute(exchangeName, amqpRoute{queue: string(queueName), bindingKey: routingKey})

	// Send Queue.Bind-Ok if not no-wait
	if noWait {
		return nil, nil
	}
	return h.buildMethodFrame(frame.Channel, ClassQueue, MethodQueueBindOk, nil), nil
}

// handleQueueUnbind handles Queue.Unbind.
func (h *AMQPHandler) handleQueueUnbind(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "queue unbind args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Queue name (shortstring)
	queueNameLen := int(args[offset])
	offset++
	if len(args) < offset+queueNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid queue name"}
	}
	queueName := []byte(h.queueNameOrLast(state, frame.Channel, string(args[offset:offset+queueNameLen])))
	offset += queueNameLen

	// Exchange name (shortstring)
	if len(args) < offset+1 {
		return nil, &ErrAMQPProtocolError{Message: "missing exchange name"}
	}
	exchangeNameLen := int(args[offset])
	offset++
	if len(args) < offset+exchangeNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid exchange name"}
	}
	exchangeName := string(args[offset : offset+exchangeNameLen])
	offset += exchangeNameLen

	// Routing key (shortstring)
	if len(args) < offset+1 {
		return nil, &ErrAMQPProtocolError{Message: "missing routing key"}
	}
	routingKeyLen := int(args[offset])
	offset++
	routingKey := ""
	if len(args) >= offset+routingKeyLen {
		routingKey = string(args[offset : offset+routingKeyLen])
	}

	// Remove binding
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		h.queuesMu.Lock()
		queue := h.channelQueueLocked(ch, string(queueName))
		if queue != nil && queue.lockedFor(session.ID) {
			h.queuesMu.Unlock()
			state.mu.Unlock()
			return h.queueLocked(frame.Channel, string(queueName), ClassQueue, MethodQueueUnbind), nil
		}
		if queue != nil {
			newBindings := make([]amqpBinding, 0, len(queue.bindings))
			for _, b := range queue.bindings {
				if b.exchange != exchangeName || b.routingKey != routingKey {
					newBindings = append(newBindings, b)
				}
			}
			queue.bindings = newBindings
		}
		h.queuesMu.Unlock()
	}
	state.mu.Unlock()
	h.removeRoute(exchangeName, amqpRoute{queue: string(queueName), bindingKey: routingKey})

	// Send Queue.Unbind-Ok (no fields)
	return h.buildMethodFrame(frame.Channel, ClassQueue, MethodQueueUnbindOk, nil), nil
}

// handleQueuePurge handles Queue.Purge.
func (h *AMQPHandler) handleQueuePurge(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "queue purge args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Queue name (shortstring)
	queueNameLen := int(args[offset])
	offset++
	if len(args) < offset+queueNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid queue name"}
	}
	queueName := []byte(h.queueNameOrLast(state, frame.Channel, string(args[offset:offset+queueNameLen])))
	offset += queueNameLen

	// Flags (1 byte): no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	noWait := (flags & 0x01) != 0

	// Purge queue messages
	var messageCount uint32
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		h.queuesMu.Lock()
		queue := h.channelQueueLocked(ch, string(queueName))
		if queue != nil && queue.lockedFor(session.ID) {
			h.queuesMu.Unlock()
			state.mu.Unlock()
			return h.queueLocked(frame.Channel, string(queueName), ClassQueue, MethodQueuePurge), nil
		}
		if queue != nil {
			messageCount = uint32(len(queue.messages))
			queue.messages = make([][]byte, 0)
		}
		h.queuesMu.Unlock()
	}
	state.mu.Unlock()

	// Send Queue.Purge-Ok if not no-wait
	if noWait {
		return nil, nil
	}

	// Queue.Purge-Ok: message-count (long)
	purgeOkArgs := &bytes.Buffer{}
	_ = binary.Write(purgeOkArgs, binary.BigEndian, messageCount)

	return h.buildMethodFrame(frame.Channel, ClassQueue, MethodQueuePurgeOk, purgeOkArgs.Bytes()), nil
}

// handleQueueDelete handles Queue.Delete.
func (h *AMQPHandler) handleQueueDelete(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "queue delete args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Queue name (shortstring)
	queueNameLen := int(args[offset])
	offset++
	if len(args) < offset+queueNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid queue name"}
	}
	queueName := h.queueNameOrLast(state, frame.Channel, string(args[offset:offset+queueNameLen]))
	offset += queueNameLen

	// Flags (1 byte): if-unused, if-empty, no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	noWait := (flags & 0x04) != 0

	if q := h.lookupQueue(queueName); q != nil && q.lockedFor(session.ID) {
		return h.queueLocked(frame.Channel, queueName, ClassQueue, MethodQueueDelete), nil
	}

	// Delete queue
	var messageCount uint32
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		queue := ch.queues[queueName]
		if queue != nil {
			h.queuesMu.Lock()
			messageCount = uint32(len(queue.messages))
			h.queuesMu.Unlock()
		}
		delete(ch.queues, queueName)
	}
	state.mu.Unlock()
	h.removeQueueRoutes(queueName)

	// Remove the queue from the registry and stop the broker client's
	// subscription to it.
	registryCount, inRegistry, err := h.deleteQueue(queueName)
	if inRegistry {
		messageCount = registryCount
	}
	if err != nil {
		return nil, err
	}

	// Send Queue.Delete-Ok if not no-wait
	if noWait {
		return nil, nil
	}

	// Queue.Delete-Ok: message-count (long)
	deleteOkArgs := &bytes.Buffer{}
	_ = binary.Write(deleteOkArgs, binary.BigEndian, messageCount)

	return h.buildMethodFrame(frame.Channel, ClassQueue, MethodQueueDeleteOk, deleteOkArgs.Bytes()), nil
}

// Basic class handlers

// handleBasicQos handles Basic.Qos.
func (h *AMQPHandler) handleBasicQos(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 7 {
		return nil, &ErrAMQPProtocolError{Message: "basic qos args too short"}
	}

	// Parse: prefetch-size (long), prefetch-count (short), global (bit)
	prefetchSize := binary.BigEndian.Uint32(args[0:4])
	prefetchCount := binary.BigEndian.Uint16(args[4:6])
	global := (args[6] & 0x01) != 0

	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		ch.prefetchSize = prefetchSize
		ch.prefetchCount = prefetchCount
		ch.prefetchGlobal = global
	}
	state.mu.Unlock()

	// Send Basic.Qos-Ok (no fields)
	return h.buildMethodFrame(frame.Channel, ClassBasic, MethodBasicQosOk, nil), nil
}

// handleBasicConsume handles Basic.Consume.
func (h *AMQPHandler) handleBasicConsume(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 4 {
		return nil, &ErrAMQPProtocolError{Message: "consume args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Queue name (shortstring)
	queueNameLen := int(args[offset])
	offset++
	if len(args) < offset+queueNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid queue name"}
	}
	queueName := h.queueNameOrLast(state, frame.Channel, string(args[offset:offset+queueNameLen]))
	offset += queueNameLen

	// Consumer tag (shortstring)
	if len(args) < offset+1 {
		return nil, &ErrAMQPProtocolError{Message: "missing consumer tag length"}
	}
	consumerTagLen := int(args[offset])
	offset++
	var consumerTag string
	if consumerTagLen > 0 {
		if len(args) < offset+consumerTagLen {
			return nil, &ErrAMQPProtocolError{Message: "invalid consumer tag"}
		}
		consumerTag = string(args[offset : offset+consumerTagLen])
	} else {
		// Generate consumer tag
		consumerTag = session.ID + "-" + queueName
	}
	offset += consumerTagLen

	// Flags (1 byte): no-local, no-ack, exclusive, no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	noLocal := (flags & 0x01) != 0
	noAck := (flags & 0x02) != 0
	exclusive := (flags & 0x04) != 0
	noWait := (flags & 0x08) != 0

	// Consuming a queue that was not declared creates it.
	if _, err := h.declareQueue(session.ID, queueName, false, false, false, false); err != nil {
		if errors.Is(err, errAMQPQueueLocked) {
			return h.queueLocked(frame.Channel, queueName, ClassBasic, MethodBasicConsume), nil
		}
		return nil, err
	}

	// Register the consumer on the connection now. It joins the registry
	// queue, and gets the messages stored before it attached, only once
	// the reply carrying its Consume-Ok is written: the read loop runs
	// the activation queued here after that write.
	key := amqpConsumerKey{channel: frame.Channel, tag: consumerTag}
	state.mu.Lock()
	if _, taken := state.consumers[key]; taken {
		state.mu.Unlock()
		return h.buildChannelClose(frame.Channel, NotAllowed,
			"NOT_ALLOWED - attempt to reuse consumer tag '"+consumerTag+"'",
			ClassBasic, MethodBasicConsume), nil
	}
	state.consumers[key] = amqpConsumer{
		queueName:   queueName,
		consumerTag: consumerTag,
		channel:     frame.Channel,
		noLocal:     noLocal,
		noAck:       noAck,
		exclusive:   exclusive,
	}
	state.mu.Unlock()

	channel := frame.Channel
	state.activations = append(state.activations, func() {
		state.mu.Lock()
		// A Basic.Cancel or Channel.Close handled in the same batch
		// removed the consumer before it was activated.
		c, ok := state.consumers[key]
		added := ok && c.queueName == queueName && c.channel == channel
		if added {
			h.addQueueConsumer(queueName, amqpQueueConsumer{
				sessionID:   session.ID,
				consumerTag: consumerTag,
				channel:     channel,
				deliveries:  state.deliveries,
			})
		}
		state.mu.Unlock()
		if added {
			// Hand the consumer the messages stored before it attached.
			h.drainQueue(queueName)
		}
	})

	// Send Basic.Consume-Ok if not no-wait
	if noWait {
		return nil, nil
	}

	// Basic.Consume-Ok: consumer-tag (shortstring)
	consumeOkArgs := &bytes.Buffer{}
	writeShortString(consumeOkArgs, consumerTag)

	return h.buildMethodFrame(frame.Channel, ClassBasic, MethodBasicConsumeOk, consumeOkArgs.Bytes()), nil
}

// handleBasicCancel handles Basic.Cancel.
func (h *AMQPHandler) handleBasicCancel(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 1 {
		return nil, &ErrAMQPProtocolError{Message: "cancel args too short"}
	}

	// Consumer tag (shortstring)
	consumerTagLen := int(args[0])
	offset := 1
	if len(args) < offset+consumerTagLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid consumer tag"}
	}
	consumerTag := string(args[offset : offset+consumerTagLen])
	offset += consumerTagLen

	// Flags (1 byte): no-wait
	var flags byte
	if len(args) > offset {
		flags = args[offset]
	}
	noWait := (flags & 0x01) != 0

	// Remove consumer, from the connection and from the registry queue,
	// under state.mu so the delivery goroutine sees both or neither.
	state.mu.Lock()
	key := amqpConsumerKey{channel: frame.Channel, tag: consumerTag}
	consumer, removed := state.consumers[key]
	if removed {
		delete(state.consumers, key)
		h.removeQueueConsumer(consumer.queueName, session.ID, frame.Channel, consumerTag)
	}
	state.mu.Unlock()
	if removed {
		h.autoDeleteQueue(consumer.queueName)
	}

	// Send Basic.Cancel-Ok if not no-wait
	if noWait {
		return nil, nil
	}

	// Basic.Cancel-Ok: consumer-tag (shortstring)
	cancelOkArgs := &bytes.Buffer{}
	writeShortString(cancelOkArgs, consumerTag)

	return h.buildMethodFrame(frame.Channel, ClassBasic, MethodBasicCancelOk, cancelOkArgs.Bytes()), nil
}

// handleBasicPublish handles Basic.Publish.
func (h *AMQPHandler) handleBasicPublish(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 4 {
		return nil, &ErrAMQPProtocolError{Message: "publish args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Exchange name (shortstring)
	exchangeNameLen := int(args[offset])
	offset++
	if len(args) < offset+exchangeNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid exchange name"}
	}
	// The exchange routes the message once its content is complete.
	exchangeName := string(args[offset : offset+exchangeNameLen])
	offset += exchangeNameLen

	// Routing key (shortstring)
	if len(args) < offset+1 {
		return nil, &ErrAMQPProtocolError{Message: "missing routing key length"}
	}
	routingKeyLen := int(args[offset])
	offset++
	if len(args) < offset+routingKeyLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid routing key"}
	}
	routingKey := string(args[offset : offset+routingKeyLen])

	// Flags (1 byte): mandatory, immediate - parsed but not used in this simplified implementation

	// Publishing needs messaging:publish on top of the upgrade's
	// messaging:subscribe.
	if err := session.Authorize("messaging", "publish"); err != nil {
		return h.buildChannelClose(frame.Channel, AccessRefused, "ACCESS_REFUSED messaging:publish", ClassBasic, MethodBasicPublish), nil
	}

	// The content arrives in the header and body frames that follow; the
	// message is published once the declared body is complete.
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch == nil {
		state.mu.Unlock()
		return h.buildChannelClose(frame.Channel, ChannelError, "CHANNEL_ERROR channel not open", ClassBasic, MethodBasicPublish), nil
	}
	ch.pending = &amqpPendingPublish{exchange: exchangeName, routingKey: routingKey}
	state.mu.Unlock()

	// Basic.Publish doesn't have a response
	return nil, nil
}

// handleContentHeader reads the body size of the pending publication on the
// frame's channel. A zero size publishes at once.
func (h *AMQPHandler) handleContentHeader(frame *AMQPFrame, state *amqpClientState) ([]byte, error) {
	// class-id (2), weight (2), body-size (8)
	if len(frame.Payload) < 12 {
		return nil, &ErrAMQPProtocolError{Message: "content header too short"}
	}
	bodySize := binary.BigEndian.Uint64(frame.Payload[4:12])

	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch == nil || ch.pending == nil || ch.pending.headerSeen {
		state.mu.Unlock()
		return h.buildChannelClose(frame.Channel, UnexpectedFrame, "UNEXPECTED_FRAME content header without Basic.Publish", ClassBasic, MethodBasicPublish), nil
	}
	if bodySize > amqpMaxBodySize {
		ch.pending = nil
		state.mu.Unlock()
		return nil, &ErrAMQPProtocolError{Message: "content body size exceeds the maximum message size"}
	}
	p := ch.pending
	p.headerSeen = true
	p.bodySize = bodySize
	if bodySize == 0 {
		ch.pending = nil
		if ch.transacted {
			ch.txPublishes = append(ch.txPublishes, *p)
			state.mu.Unlock()
			return nil, nil
		}
	}
	state.mu.Unlock()

	if bodySize == 0 {
		return nil, h.publishRouted(p.exchange, p.routingKey, []byte{})
	}
	return nil, nil
}

// handleContentBody appends a body frame to the pending publication on the
// frame's channel and publishes the body when it reaches the declared size.
func (h *AMQPHandler) handleContentBody(frame *AMQPFrame, state *amqpClientState) ([]byte, error) {
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch == nil || ch.pending == nil || !ch.pending.headerSeen {
		state.mu.Unlock()
		return h.buildChannelClose(frame.Channel, UnexpectedFrame, "UNEXPECTED_FRAME content body without content header", ClassBasic, MethodBasicPublish), nil
	}
	p := ch.pending
	if uint64(len(p.body))+uint64(len(frame.Payload)) > p.bodySize {
		ch.pending = nil
		state.mu.Unlock()
		return nil, &ErrAMQPProtocolError{Message: "content body exceeds the declared body size"}
	}
	p.body = append(p.body, frame.Payload...)
	complete := uint64(len(p.body)) == p.bodySize
	if complete {
		ch.pending = nil
		if ch.transacted {
			ch.txPublishes = append(ch.txPublishes, *p)
			state.mu.Unlock()
			return nil, nil
		}
	}
	state.mu.Unlock()

	if complete {
		return nil, h.publishRouted(p.exchange, p.routingKey, p.body)
	}
	return nil, nil
}

// publishRouted publishes body to every queue a publication to exchange
// with routingKey reaches. It tries every target and returns the first
// error.
func (h *AMQPHandler) publishRouted(exchange, routingKey string, body []byte) error {
	var firstErr error
	for _, queue := range h.routeTargets(exchange, routingKey) {
		if err := h.hub.Publish(queue, body, 0, false); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// declareExchangeType records a declared exchange's type in the
// tenant-wide registry. When the exchange already exists with another
// type it changes nothing and returns that type and false.
func (h *AMQPHandler) declareExchangeType(name, typ string) (existing string, ok bool) {
	h.routesMu.Lock()
	defer h.routesMu.Unlock()
	if h.exchangeTypes == nil {
		h.exchangeTypes = make(map[string]string)
	}
	if current, found := h.exchangeTypes[name]; found && current != typ {
		return current, false
	}
	h.exchangeTypes[name] = typ
	return typ, true
}

// removeExchange drops a deleted exchange's type and its bindings.
func (h *AMQPHandler) removeExchange(name string) {
	h.routesMu.Lock()
	defer h.routesMu.Unlock()
	delete(h.exchangeTypes, name)
	delete(h.routes, name)
}

// addRoute records a Queue.Bind unless the same binding already exists.
func (h *AMQPHandler) addRoute(exchange string, r amqpRoute) {
	h.routesMu.Lock()
	defer h.routesMu.Unlock()
	if h.routes == nil {
		h.routes = make(map[string][]amqpRoute)
	}
	if slices.Contains(h.routes[exchange], r) {
		return
	}
	h.routes[exchange] = append(h.routes[exchange], r)
}

// removeRoute removes the binding a Queue.Unbind names.
func (h *AMQPHandler) removeRoute(exchange string, r amqpRoute) {
	h.routesMu.Lock()
	defer h.routesMu.Unlock()
	kept := slices.DeleteFunc(h.routes[exchange], func(x amqpRoute) bool { return x == r })
	if len(kept) == 0 {
		delete(h.routes, exchange)
		return
	}
	h.routes[exchange] = kept
}

// removeQueueRoutes removes every binding to a deleted queue.
func (h *AMQPHandler) removeQueueRoutes(queue string) {
	h.routesMu.Lock()
	defer h.routesMu.Unlock()
	for exchange, rs := range h.routes {
		kept := slices.DeleteFunc(rs, func(x amqpRoute) bool { return x.queue == queue })
		if len(kept) == 0 {
			delete(h.routes, exchange)
			continue
		}
		h.routes[exchange] = kept
	}
}

// deleteExclusiveQueues deletes the exclusive queues sessionID declared,
// with their routes and broker subscriptions, when its connection ends.
func (h *AMQPHandler) deleteExclusiveQueues(sessionID string) {
	var names []string
	h.queuesMu.Lock()
	for name, queue := range h.queues {
		if queue.exclusive && queue.owner == sessionID {
			names = append(names, name)
		}
	}
	h.queuesMu.Unlock()
	for _, name := range names {
		h.removeQueueRoutes(name)
		// A hub error is ignored here, as elsewhere in connection cleanup.
		_, _, _ = h.deleteQueue(name)
	}
}

// routeTargets returns the queues a publication to exchange with
// routingKey reaches, in sorted order without duplicates. The default
// exchange ("") routes to the queue named by the routing key. A fanout
// exchange routes to every bound queue, a topic exchange matches binding
// keys with amqpTopicMatch, and every other exchange matches keys exactly.
// An unroutable publication reaches no queue and is dropped.
func (h *AMQPHandler) routeTargets(exchange, routingKey string) []string {
	if exchange == "" {
		return []string{routingKey}
	}
	h.routesMu.RLock()
	typ := h.exchangeTypes[exchange]
	var targets []string
	for _, r := range h.routes[exchange] {
		var match bool
		switch typ {
		case "fanout":
			match = true
		case "topic":
			match = amqpTopicMatch(r.bindingKey, routingKey)
		default:
			match = r.bindingKey == routingKey
		}
		if match {
			targets = append(targets, r.queue)
		}
	}
	h.routesMu.RUnlock()
	slices.Sort(targets)
	return slices.Compact(targets)
}

// amqpTopicMatch reports whether routingKey matches the AMQP topic
// binding key pattern: words are separated by '.', '*' matches exactly
// one word and '#' matches zero or more words.
func amqpTopicMatch(pattern, routingKey string) bool {
	return amqpTopicMatchWords(strings.Split(pattern, "."), strings.Split(routingKey, "."))
}

// amqpTopicMatchWords matches pattern words against routing key words with
// a two-row dynamic program, without recursion. It costs
// O(len(pattern) x len(key)) time and O(len(key)) memory, whatever the
// number of '#' words in the pattern.
func amqpTopicMatchWords(pattern, key []string) bool {
	// cur[j] reports whether the pattern words seen so far match key[:j].
	cur := make([]bool, len(key)+1)
	next := make([]bool, len(key)+1)
	cur[0] = true
	for _, word := range pattern {
		for j := 0; j <= len(key); j++ {
			switch word {
			case "#":
				next[j] = cur[j] || (j > 0 && next[j-1])
			case "*":
				next[j] = j > 0 && cur[j-1]
			default:
				next[j] = j > 0 && cur[j-1] && key[j-1] == word
			}
		}
		cur, next = next, cur
	}
	return cur[len(key)]
}

// handleBasicGet handles Basic.Get.
func (h *AMQPHandler) handleBasicGet(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 3 {
		return nil, &ErrAMQPProtocolError{Message: "get args too short"}
	}

	// Skip reserved-1 (short, 2 bytes)
	offset := 2

	// Queue name (shortstring)
	queueNameLen := int(args[offset])
	offset++
	if len(args) < offset+queueNameLen {
		return nil, &ErrAMQPProtocolError{Message: "invalid queue name"}
	}
	queueName := h.queueNameOrLast(state, frame.Channel, string(args[offset:offset+queueNameLen]))
	offset += queueNameLen

	// Flags (1 byte): no-ack
	var noAck bool
	if len(args) > offset {
		noAck = (args[offset] & 0x01) != 0
	}

	// Try to get a message from the queue
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	var message []byte
	var messageCount uint32
	if ch != nil {
		h.queuesMu.Lock()
		queue := h.channelQueueLocked(ch, queueName)
		if queue != nil && queue.lockedFor(session.ID) {
			h.queuesMu.Unlock()
			state.mu.Unlock()
			return h.queueLocked(frame.Channel, queueName, ClassBasic, MethodBasicGet), nil
		}
		var found bool
		if queue != nil {
			if len(queue.messages) > 0 {
				message, found = queue.messages[0], true
				if message == nil {
					message = []byte{}
				}
				queue.messages = queue.messages[1:]
				messageCount = uint32(len(queue.messages))
			}
		}
		h.queuesMu.Unlock()
		if found {
			if !noAck {
				ch.nextDeliveryTag++
				ch.unackedMessages[ch.nextDeliveryTag] = &amqpUnackedMessage{
					deliveryTag: ch.nextDeliveryTag,
					queue:       queueName,
					payload:     message,
				}
			}
		}
	}
	deliveryTag := uint64(0)
	if ch != nil {
		deliveryTag = ch.nextDeliveryTag
	}
	frameMax := state.frameMax
	state.mu.Unlock()

	if message == nil {
		// Send Basic.Get-Empty with reserved-1 (shortstring, empty)
		getEmptyArgs := &bytes.Buffer{}
		writeShortString(getEmptyArgs, "") // reserved-1
		return h.buildMethodFrame(frame.Channel, ClassBasic, MethodBasicGetEmpty, getEmptyArgs.Bytes()), nil
	}

	// Send Basic.Get-Ok: delivery-tag (longlong), redelivered (bit), exchange (shortstring), routing-key (shortstring), message-count (long)
	getOkArgs := &bytes.Buffer{}
	_ = binary.Write(getOkArgs, binary.BigEndian, deliveryTag)
	getOkArgs.WriteByte(0)                 // redelivered flag, always false here
	writeShortString(getOkArgs, "")        // exchange
	writeShortString(getOkArgs, queueName) // routing-key
	_ = binary.Write(getOkArgs, binary.BigEndian, messageCount)

	methodFrame := h.buildMethodFrame(frame.Channel, ClassBasic, MethodBasicGetOk, getOkArgs.Bytes())
	return append(methodFrame, h.buildContentFrames(frame.Channel, message, frameMax)...), nil
}

// handleBasicAck handles Basic.Ack.
func (h *AMQPHandler) handleBasicAck(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 9 {
		return nil, &ErrAMQPProtocolError{Message: "ack args too short"}
	}

	// Parse: delivery-tag (longlong), multiple (bit)
	deliveryTag := binary.BigEndian.Uint64(args[0:8])
	multiple := (args[8] & 0x01) != 0

	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		if multiple {
			// Acknowledge all messages up to and including delivery-tag
			for tag := range ch.unackedMessages {
				if tag <= deliveryTag {
					delete(ch.unackedMessages, tag)
				}
			}
		} else {
			delete(ch.unackedMessages, deliveryTag)
		}
	}
	state.mu.Unlock()

	// Basic.Ack has no response
	return nil, nil
}

// handleBasicReject handles Basic.Reject.
func (h *AMQPHandler) handleBasicReject(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	if len(args) < 9 {
		return nil, &ErrAMQPProtocolError{Message: "reject args too short"}
	}

	// Parse: delivery-tag (longlong), then the requeue bit. The requeue bit
	// puts the retained payload back at the front of its queue; otherwise
	// the message is dropped.
	deliveryTag := binary.BigEndian.Uint64(args[0:8])
	requeue := args[8]&0x01 != 0

	state.mu.Lock()
	var msg *amqpUnackedMessage
	var found bool
	if ch := state.channels[frame.Channel]; ch != nil {
		msg, found = ch.unackedMessages[deliveryTag]
		delete(ch.unackedMessages, deliveryTag)
	}
	state.mu.Unlock()

	if requeue && found && msg != nil {
		h.requeue(msg.queue, msg.payload)
	}

	// Basic.Reject has no response
	return nil, nil
}

// handleBasicRecoverAsync handles Basic.Recover-Async (deprecated).
func (h *AMQPHandler) handleBasicRecoverAsync(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse: requeue (bit)
	// This is deprecated, just acknowledge receipt
	// No response for async version
	return nil, nil
}

// handleBasicRecover handles Basic.Recover.
func (h *AMQPHandler) handleBasicRecover(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	// Parse: requeue (bit)
	// In a full implementation, we'd redeliver unacknowledged messages

	// Send Basic.Recover-Ok (no fields)
	return h.buildMethodFrame(frame.Channel, ClassBasic, MethodBasicRecoverOk, nil), nil
}

// Tx class handlers

// handleTxSelect handles Tx.Select.
func (h *AMQPHandler) handleTxSelect(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	if ch != nil {
		ch.transacted = true
	}
	state.mu.Unlock()

	// Send Tx.Select-Ok (no fields)
	return h.buildMethodFrame(frame.Channel, ClassTx, MethodTxSelectOk, nil), nil
}

// handleTxCommit handles Tx.Commit.
func (h *AMQPHandler) handleTxCommit(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	transacted := ch != nil && ch.transacted
	var pending []amqpPendingPublish
	if transacted {
		pending = ch.txPublishes
		ch.txPublishes = nil
	}
	state.mu.Unlock()

	if !transacted {
		return h.buildChannelClose(frame.Channel, PreconditionFailed, "channel is not transacted", ClassTx, MethodTxCommit), nil
	}

	// Publish the held publications in the order they were made.
	var firstErr error
	for _, p := range pending {
		if err := h.publishRouted(p.exchange, p.routingKey, p.body); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}

	// Send Tx.Commit-Ok (no fields)
	return h.buildMethodFrame(frame.Channel, ClassTx, MethodTxCommitOk, nil), nil
}

// handleTxRollback handles Tx.Rollback.
func (h *AMQPHandler) handleTxRollback(ctx context.Context, frame *AMQPFrame, args []byte, session *ws.Session, state *amqpClientState) ([]byte, error) {
	state.mu.Lock()
	ch := state.channels[frame.Channel]
	transacted := ch != nil && ch.transacted
	if transacted {
		ch.txPublishes = nil
	}
	state.mu.Unlock()

	if !transacted {
		return h.buildChannelClose(frame.Channel, PreconditionFailed, "channel is not transacted", ClassTx, MethodTxRollback), nil
	}

	// Send Tx.Rollback-Ok (no fields)
	return h.buildMethodFrame(frame.Channel, ClassTx, MethodTxRollbackOk, nil), nil
}

// handleHeartbeat handles heartbeat frames.
func (h *AMQPHandler) handleHeartbeat(frame *AMQPFrame) ([]byte, error) {
	// Respond with heartbeat
	return h.buildFrame(FrameHeartbeat, 0, nil), nil
}

// buildChannelClose builds a Channel.Close method frame.
func (h *AMQPHandler) buildChannelClose(channel uint16, replyCode uint16, replyText string, classID, methodID uint16) []byte {
	args := &bytes.Buffer{}
	_ = binary.Write(args, binary.BigEndian, replyCode)
	writeShortString(args, replyText)
	_ = binary.Write(args, binary.BigEndian, classID)
	_ = binary.Write(args, binary.BigEndian, methodID)
	return h.buildMethodFrame(channel, ClassChannel, MethodChannelClose, args.Bytes())
}

// buildBasicDeliver builds a Basic.Deliver method frame followed by its
// content header and, for a non-empty payload, its body frame.
func (h *AMQPHandler) buildBasicDeliver(channel uint16, consumerTag string, deliveryTag uint64, routingKey string, payload []byte, frameMax uint32) []byte {
	// Build method frame
	// Basic.Deliver: consumer-tag (shortstring), delivery-tag (longlong), redelivered (bit), exchange (shortstring), routing-key (shortstring)
	methodArgs := &bytes.Buffer{}
	writeShortString(methodArgs, consumerTag)
	_ = binary.Write(methodArgs, binary.BigEndian, deliveryTag)
	methodArgs.WriteByte(0)          // redelivered flag, always false here
	writeShortString(methodArgs, "") // exchange
	writeShortString(methodArgs, routingKey)

	methodFrame := h.buildMethodFrame(channel, ClassBasic, MethodBasicDeliver, methodArgs.Bytes())

	return append(methodFrame, h.buildContentFrames(channel, payload, frameMax)...)
}

// buildContentFrames builds the content header frame for payload and, when
// payload is not empty, its body frames, each no larger than frameMax bytes
// encoded (0 means amqpDefaultFrameMax). AMQP 0-9-1 sends the content
// header after Basic.Deliver and Basic.Get-Ok even when the body is empty.
func (h *AMQPHandler) buildContentFrames(channel uint16, payload []byte, frameMax uint32) []byte {
	if frameMax == 0 {
		frameMax = amqpDefaultFrameMax
	}
	if frameMax < amqpMinFrameMax {
		frameMax = amqpMinFrameMax
	}
	headerPayload := &bytes.Buffer{}
	_ = binary.Write(headerPayload, binary.BigEndian, ClassBasic)           // class-id
	_ = binary.Write(headerPayload, binary.BigEndian, uint16(0))            // weight (reserved)
	_ = binary.Write(headerPayload, binary.BigEndian, uint64(len(payload))) // body-size
	_ = binary.Write(headerPayload, binary.BigEndian, uint16(0))            // property-flags (no properties)
	result := h.buildFrame(FrameHeader, channel, headerPayload.Bytes())
	chunk := int(frameMax) - amqpFrameOverhead
	for rest := payload; len(rest) > 0; {
		n := min(chunk, len(rest))
		result = append(result, h.buildFrame(FrameBody, channel, rest[:n])...)
		rest = rest[n:]
	}
	return result
}

// MessagesReceived returns the total number of messages received.
func (h *AMQPHandler) MessagesReceived() uint64 {
	return h.messagesReceived.Load()
}

// MessagesSent returns the total number of messages sent.
func (h *AMQPHandler) MessagesSent() uint64 {
	return h.messagesSent.Load()
}

// ResetCounters resets the message counters.
func (h *AMQPHandler) ResetCounters() {
	h.messagesReceived.Store(0)
	h.messagesSent.Store(0)
}

// Hub returns the underlying pub/sub hub.
func (h *AMQPHandler) Hub() PubSubHub {
	return h.hub
}

// ClientCount returns the number of connected clients.
func (h *AMQPHandler) ClientCount() int {
	h.clientsMu.RLock()
	defer h.clientsMu.RUnlock()
	return len(h.clients)
}

// Helper functions for AMQP encoding

// writeShortString writes a short string (length byte + string bytes).
func writeShortString(buf *bytes.Buffer, s string) {
	if len(s) > 255 {
		s = s[:255]
	}
	buf.WriteByte(byte(len(s)))
	buf.WriteString(s)
}

// writeLongString writes a long string (4-byte length + string bytes).
func writeLongString(buf *bytes.Buffer, s string) {
	_ = binary.Write(buf, binary.BigEndian, uint32(len(s)))
	buf.WriteString(s)
}

// writeTable writes an AMQP field table.
func writeTable(buf *bytes.Buffer, table map[string]interface{}) {
	tableBuf := &bytes.Buffer{}
	for key, value := range table {
		writeShortString(tableBuf, key)
		switch v := value.(type) {
		case string:
			tableBuf.WriteByte('S') // Long string type
			writeLongString(tableBuf, v)
		case int:
			tableBuf.WriteByte('I') // Signed 32-bit integer
			_ = binary.Write(tableBuf, binary.BigEndian, int32(v))
		case int32:
			tableBuf.WriteByte('I') // Signed 32-bit integer
			_ = binary.Write(tableBuf, binary.BigEndian, v)
		case int64:
			tableBuf.WriteByte('l') // Signed 64-bit integer
			_ = binary.Write(tableBuf, binary.BigEndian, v)
		case bool:
			tableBuf.WriteByte('t') // Boolean
			if v {
				tableBuf.WriteByte(1)
			} else {
				tableBuf.WriteByte(0)
			}
		case map[string]interface{}:
			tableBuf.WriteByte('F') // Nested table
			writeTable(tableBuf, v)
		default:
			// Skip unknown types
		}
	}
	_ = binary.Write(buf, binary.BigEndian, uint32(tableBuf.Len()))
	buf.Write(tableBuf.Bytes())
}
