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

package server

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
)

// =============================================================================
// The first responder's Signal channels
// =============================================================================
//
// Signal is the preferred channel: end-to-end encrypted, so it alone carries
// an item's details (the dispatcher keeps a sensitive body off Slack). Each of
// a tenant's signal_recipients becomes one channel, sent from the one account
// in sdlc.first_responder.signal, so a recipient whose delivery failed is
// retried alone. Every delivery asks the permission system
// first: a recipient's QuicBaaS subject must hold sdlc:read in the tenant on
// the roles and attributes stored on its user record now, and its account must
// be one that may log in, so a revoked role, an attribute policy that denies it
// or a suspended account stops the messages without a config change.
//
// The Signal client is composed by the daemon, not here: pkg/server is linked
// into the QuicBaaS SDK (its embedded server), and the SDK's consumers must
// not link the Signal bridge. cmd/quicbaasd, built with the tag
// quicbaas_signal, calls SetSDLCSignalNotifierOpener with
// pkg/signalbridge/firstresponder; without it a configuration that lists
// signal_recipients is refused with errSDLCNoSignalNotifier.

// SDLCRecipientRoleResolver reads the roles and the attributes a subject holds
// in a tenant now, as stored on its user record. An unknown subject, and an
// account that may not log in, hold neither.
type SDLCRecipientRoleResolver interface {
	RecipientGrants(ctx context.Context, tenantID, subjectID string) (roles []string, attributes map[string]string, err error)
}

// SDLCSignalNotifier sends the first responder's notifications over Signal.
type SDLCSignalNotifier interface {
	// Channels are one tenant's channels, one for each of its
	// signal_recipients in the order given, so a failed recipient is retried
	// alone. Each asks the authorizer the notifier was opened with before
	// every delivery, and fails for a recipient it does not allow.
	Channels(recipients []config.SDLCFirstResponderSignalRecipient) ([]notify.Channel, error)
	// Close frees the Signal client, after the last delivery.
	Close() error
}

// SDLCSignalNotifierOpener opens the notifier that sends from the account in
// cfg. authorizer is the node's composed RBAC and ABAC authorizer and roles
// reads a recipient's stored roles and attributes: together they decide who
// may receive a tenant's notifications.
type SDLCSignalNotifierOpener func(ctx context.Context, cfg config.SDLCFirstResponderSignal, authorizer qrdbsdk.Authorizer,
	roles SDLCRecipientRoleResolver, log interfaces.Logger) (SDLCSignalNotifier, error)

// openSDLCSignal is the composed Signal notifier; nil in a build without
// Signal support.
var openSDLCSignal SDLCSignalNotifierOpener

// SetSDLCSignalNotifierOpener composes the first responder's Signal notifier
// and returns the opener it replaces, nil for none. A daemon built with the tag
// quicbaas_signal calls it once at start-up, before the SDLC module starts.
func SetSDLCSignalNotifierOpener(open SDLCSignalNotifierOpener) SDLCSignalNotifierOpener {
	previous := openSDLCSignal
	openSDLCSignal = open
	return previous
}

// errSDLCNoSignalNotifier is returned when no Signal notifier is composed: this
// build has no Signal support. A daemon built with the tag quicbaas_signal has
// it.
var errSDLCNoSignalNotifier = errors.New("a tenant lists signal_recipients, and this build has no Signal support; use a quicbaasd built with the build tag quicbaas_signal")

// usesSDLCSignal reports whether any tenant lists Signal recipients.
func usesSDLCSignal(cfg config.SDLCFirstResponder) bool {
	for _, tenant := range cfg.Tenants {
		if len(tenant.SignalRecipients) > 0 {
			return true
		}
	}
	return false
}

// openSDLCSignalNotifier opens the composed Signal notifier for the account in
// cfg. Its recipients are decided by the node's composed RBAC and ABAC
// authorizer on the roles and attributes stored on their user records.
func (s *Server) openSDLCSignalNotifier(ctx context.Context, cfg config.SDLCFirstResponderSignal) (SDLCSignalNotifier, error) {
	if openSDLCSignal == nil {
		return nil, errSDLCNoSignalNotifier
	}
	return openSDLCSignal(ctx, cfg, lazyNodeAuthorizer(s.capturedNodeAuthorizer),
		identityStoreRecipientRoles(s.sdlcIdentityStore), logger.NewAdapter(s.logger))
}

// lazyNodeAuthorizer asks the node authorizer captured when the node was
// built. Before that there is none, and the check cannot decide: an error,
// so the recipient is skipped rather than allowed.
type lazyNodeAuthorizer func() qrdbsdk.Authorizer

var errNodeAuthorizerNotBuilt = errors.New("the node's authorizer is not built")

func (f lazyNodeAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	authz := f()
	if authz == nil {
		return errNodeAuthorizerNotBuilt
	}
	return authz.Authorize(ctx, identity, resource, action)
}

// recipientSourceAttribute marks every recipient's attributes. go-qrdb turns
// an empty attribute map into a namespace in which every attribute counts as
// present; the constant entry keeps a missing attribute missing, so a policy
// that denies on absence denies a user with no attributes.
const (
	recipientSourceAttribute = "quicbaas.recipient_source"
	recipientSourceValue     = "user_record"
)

// identityStoreRecipientRoles reads a recipient's roles and attributes from
// its user record: a subject with "@" is the email the user logs in with, any
// other a username. An unknown subject, and an account that may not log in,
// hold neither.
type identityStoreRecipientRoles func(context.Context) (*iam.IdentityStore, error)

var errIdentityStoreUnavailable = errors.New("identity store unavailable")

func (f identityStoreRecipientRoles) RecipientGrants(ctx context.Context, tenantID, subjectID string) (roles []string, attributes map[string]string, err error) {
	store, err := f(ctx)
	if err != nil {
		return nil, nil, err
	}
	if store == nil {
		return nil, nil, errIdentityStoreUnavailable
	}
	var user *iam.User
	if strings.Contains(subjectID, "@") {
		user, err = store.GetUserByEmail(ctx, tenantID, subjectID)
	} else {
		user, err = store.GetUserByUsername(ctx, tenantID, subjectID)
	}
	if iam.IsUserNotFound(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if user == nil || !user.CanAuthenticate() {
		return nil, nil, nil
	}
	attributes = maps.Clone(user.Attributes)
	if attributes == nil {
		attributes = make(map[string]string, 1)
	}
	attributes[recipientSourceAttribute] = recipientSourceValue
	return slices.Clone(user.Roles), attributes, nil
}

// sdlcIdentityStore is the node's identity store, for the recipient check.
func (s *Server) sdlcIdentityStore(ctx context.Context) (*iam.IdentityStore, error) {
	accessor, ok := s.quicBaaSService.(identityStoreAccessor)
	if !ok {
		return nil, errIdentityStoreUnavailable
	}
	return accessor.GetIdentityStore(ctx)
}
