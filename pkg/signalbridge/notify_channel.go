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

package signalbridge

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
)

// notifyChannelName is the Name of a NotifyChannel configured without one.
const notifyChannelName = "signal"

// NotifySender sends one Signal message. SignalClient implements it.
type NotifySender interface {
	Send(ctx context.Context, msg OutboundMessage) error
}

var _ NotifySender = (*SignalClient)(nil)

var _ notify.Channel = (*NotifyChannel)(nil)

// NotifyTarget is one Signal direct-message recipient of notifications.
// Only direct messages are supported: the Signal protocol adapter has no
// group messaging, so a group target is refused.
type NotifyTarget struct {
	// ConversationID is the recipient's ACI.
	ConversationID string

	// Kind must be ConversationDM; ConversationGroup is refused.
	Kind ConversationKind

	// SubjectID is the QuicBaaS subject the recipient's ACI is linked to.
	// Required: the recipient is a person who must pass the permission
	// check.
	SubjectID string
}

// NotifyChannelConfig configures a NotifyChannel.
type NotifyChannelConfig struct {
	// Sender sends the messages. Required.
	Sender NotifySender

	// Name is the channel's name, which a dispatcher writes into the text
	// other channels carry: it must not hold the subject or the ACI. Empty
	// means "signal"; two channels of one dispatcher need different names.
	Name string

	// Target is the direct-message recipient of the notifications.
	// Required; a group target is refused, so give each member a channel.
	Target NotifyTarget

	// Authorizer decides whether the target's subject may receive a
	// tenant's notifications. Required.
	Authorizer notify.RecipientAuthorizer
}

// NotifyChannel delivers notifications to one recipient over Signal, the
// end-to-end encrypted channel the dispatcher always tries first. One channel
// has one recipient, so its result is that recipient's own and a caller can
// retry a failed recipient without sending to the others again.
type NotifyChannel struct {
	sender     NotifySender
	name       string
	target     NotifyTarget
	authorizer notify.RecipientAuthorizer
}

// NewNotifyChannel validates cfg and returns a NotifyChannel. Every refusal
// is an *Error of kind ErrKindInvalidInput.
func NewNotifyChannel(cfg NotifyChannelConfig) (*NotifyChannel, error) {
	const op = "signalbridge.NewNotifyChannel"
	if cfg.Sender == nil {
		return nil, newError(op, ErrKindInvalidInput, "sender is required")
	}
	if cfg.Target == (NotifyTarget{}) {
		return nil, newError(op, ErrKindInvalidInput, "a target is required")
	}
	if cfg.Target.ConversationID == "" {
		return nil, newError(op, ErrKindInvalidInput, "target: conversation id is required")
	}
	switch cfg.Target.Kind {
	case ConversationDM:
		if cfg.Target.SubjectID == "" {
			return nil, newError(op, ErrKindInvalidInput, "target: a direct-message target needs a subject id")
		}
		if cfg.Authorizer == nil {
			return nil, newError(op, ErrKindInvalidInput, "target: a direct-message target needs a recipient authorizer")
		}
	case ConversationGroup:
		return nil, newError(op, ErrKindInvalidInput, "target: group delivery is not supported; give each member a channel of its own")
	default:
		return nil, newError(op, ErrKindInvalidInput, "target: kind must be direct message")
	}
	name := cfg.Name
	if name == "" {
		name = notifyChannelName
	}
	return &NotifyChannel{sender: cfg.Sender, name: name, target: cfg.Target, authorizer: cfg.Authorizer}, nil
}

// Name returns the configured name, "signal" by default.
func (c *NotifyChannel) Name() string { return c.name }

// Secure returns true: Signal is end-to-end encrypted.
func (c *NotifyChannel) Secure() bool { return true }

// Deliver sends notify.Text(n) to the target as a direct message. The
// authorizer is asked first, each time: a target whose subject it does not
// permit, or whose check errors, is not sent to (fail closed) and the error is
// an *Error of kind ErrKindUnauthorized. A failed send is one of kind
// ErrKindTransport that wraps the sender's. The channel's messages name the
// subject, never the recipient's ACI.
func (c *NotifyChannel) Deliver(ctx context.Context, n notify.Notification) error {
	const op = "signalbridge.NotifyChannel.Deliver"
	ok, err := c.authorizer.MayReceive(ctx, n.TenantID, c.target.SubjectID)
	if err != nil {
		return wrapError(op, ErrKindUnauthorized, err,
			"subject "+c.target.SubjectID+" could not be checked for tenant notifications")
	}
	if !ok {
		return newError(op, ErrKindUnauthorized,
			"subject "+c.target.SubjectID+" may not receive tenant notifications")
	}
	err = c.sender.Send(ctx, OutboundMessage{ConversationID: c.target.ConversationID, Kind: ConversationDM, Body: notify.Text(n)})
	if err != nil {
		return wrapError(op, ErrKindTransport, err, "send to subject "+c.target.SubjectID+" failed")
	}
	return nil
}
